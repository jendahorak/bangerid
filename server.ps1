# Controls the Bangerid server in the background.
# Usage: ./server.ps1 [start|stop|restart|status|log]
#   start   Build and start the server. Does nothing if it already runs.
#   stop    Stop the server.
#   restart Rebuild and restart. Use after a change to Go code or templates.
#   status  Show if the server runs.
#   log     Show the last log lines.
param(
    [ValidateSet('start', 'stop', 'restart', 'status', 'log')]
    [string]$Command = 'start'
)

$ErrorActionPreference = 'Stop'
$Root = $PSScriptRoot
$Port = 3000
$Binary = Join-Path $Root 'bin/bangerid.exe'
$LogFile = Join-Path $Root 'bin/server.log'
$ErrFile = Join-Path $Root 'bin/server.err.log'

# The listening process on the port is the source of truth. No PID file is needed.
function Get-ServerProcess {
    $conn = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($conn) { Get-Process -Id $conn.OwningProcess -ErrorAction SilentlyContinue }
}

function Start-Server {
    $proc = Get-ServerProcess
    if ($proc) {
        Write-Output "Server already runs (PID $($proc.Id)) at http://127.0.0.1:$Port"
        return
    }

    # Build first. A build error stops here and the old state stays.
    go build -o $Binary ./cmd/server
    if ($LASTEXITCODE -ne 0) { throw 'Build failed' }

    # Working directory must be the repo root: templates and .env use relative paths.
    Start-Process -FilePath $Binary -WorkingDirectory $Root -WindowStyle Hidden `
        -RedirectStandardOutput $LogFile -RedirectStandardError $ErrFile | Out-Null

    # Wait until the port listens, so the caller knows the server is ready.
    for ($i = 0; $i -lt 50; $i++) {
        Start-Sleep -Milliseconds 100
        $proc = Get-ServerProcess
        if ($proc) {
            Write-Output "Server started (PID $($proc.Id)) at http://127.0.0.1:$Port"
            return
        }
    }
    Get-Content $ErrFile -Tail 20 -ErrorAction SilentlyContinue
    throw 'Server did not start. See the log above.'
}

function Stop-Server {
    $proc = Get-ServerProcess
    if (-not $proc) {
        Write-Output 'Server does not run'
        return
    }
    Stop-Process -Id $proc.Id -Force
    Write-Output "Server stopped (PID $($proc.Id))"
}

switch ($Command) {
    'start'   { Start-Server }
    'stop'    { Stop-Server }
    'restart' { Stop-Server; Start-Server }
    'status'  {
        $proc = Get-ServerProcess
        if ($proc) { Write-Output "Server runs (PID $($proc.Id)) at http://127.0.0.1:$Port" }
        else { Write-Output 'Server does not run' }
    }
    'log'     { Get-Content $ErrFile, $LogFile -Tail 30 -ErrorAction SilentlyContinue }
}
