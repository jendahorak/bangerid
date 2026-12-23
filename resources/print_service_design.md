# Print Service: First Design Skim

Status: idea. Not implemented. Open questions for the printer are at the end.

## Goal

A hidden part of Bangerid. The user arranges a grid (source, sort order, shape) as now. A form next to the grid sets the print parameters. The server fetches the best cover images from Spotify, renders the poster at print resolution, and returns a print file.

## The Hard Limit: Source Resolution

Spotify covers are at most 640 x 640 px. No API gives a larger size. This one fact drives the whole design.

Print size of one cover at a given resolution:

| DPI | Cover edge (640 px) | Use |
|---|---|---|
| 300 | 5.4 cm | close view (photo book, A4) |
| 200 | 8.1 cm | normal poster |
| 150 | 10.8 cm | large poster, view from 1 m and more |
| 100 | 16.3 cm | very large poster, view from 2 m and more |

Rule: the tile size on paper sets the needed DPI. A large poster is no problem if it has many tiles. A large poster with few, big tiles will look soft.

Example: A1 (59.4 x 84.1 cm), 10 columns. Tile edge = 5.9 cm. At 640 px that is about 275 DPI. Good quality.

The form must show the effective DPI of one tile and warn below about 150.

## Flow

```
grid screen (secret route) ── sort, shape, source as now
   │ form: format, orientation, columns, margins, gap, bleed, output type
   │ preview: a low-resolution render in the browser (64 px covers)
   ▼
POST /print/render ── the server:
   1. builds the same track order as the grid (same sort code)
   2. fetches each cover at 640 px (Spotify CDN), with a disk cache
   3. computes the layout in millimeters, then in pixels at the target DPI
   4. scales and draws each cover into the poster image
   5. encodes the output file
   ▼
GET /print/{job} ── the file, as a download
```

## Form Fields

Required:
- Format: A4, A3, A2, A1, A0, B-series, or custom width x height in mm.
- Orientation: portrait or landscape.
- Columns (rows follow from the format and the tile aspect, which is square).
- Target DPI: default 300, the printer decides the real value.
- Margin (mm) and gap between tiles (mm).
- Bleed (mm): usual value 3 mm. Ask the printer.
- Output type: PDF, TIFF or PNG.

Optional (later):
- Background color (gap color).
- Title text (font, size, position).
- Crop marks.
- Unavailable tracks: include or skip (the grid filter already exists).

## Rendering

- Do the layout in millimeters. Convert to pixels once: `px = mm / 25.4 * dpi`. This keeps every format exact.
- Scale covers with a good filter. Go standard `image/draw` has only nearest-neighbor scaling. Use `golang.org/x/image/draw` with `CatmullRom`. This is the one new dependency, and the standard library cannot do this job.
- Upscaling above 640 px adds no detail. It only avoids visible pixels. CatmullRom is enough. AI upscaling is a possible later step, not in the first version.

### Memory

A full poster in memory is large (RGBA, 4 bytes per pixel):

| Format | 300 DPI pixels | Memory |
|---|---|---|
| A2 | 4961 x 7016 | 139 MB |
| A1 | 7016 x 9933 | 279 MB |
| A0 | 9933 x 14043 | 558 MB |

A small VPS (4 GB, see `deployment_design.md`) can render one large poster at a time. So:
- Run one render job at a time (a queue with one worker).
- Use RGB with no alpha where the encoder allows it.
- For A0 and larger at 300 DPI: render in horizontal strips and write the file strip by strip (TIFF supports this), or place each cover as a separate image in a PDF (see below).

### PDF Option (probably the best)

A PDF does not need one giant bitmap. Each cover is embedded once as its own 640 px image and placed at the exact mm position. The printer's RIP does the scaling.
- Memory: small, about the size of the covers (100 tiles x 640 px JPEG = about 10 to 20 MB).
- File size: small.
- Sizes: any, also very large.
- Needs a PDF library (for example `github.com/go-pdf/fpdf`). Check if the printer needs PDF/X (PDF/X-1a or PDF/X-4).

A bitmap (TIFF or PNG) is the fallback for printers that want one raster file.

## Color

- Spotify covers are sRGB JPEG. Printers print CMYK.
- Simple path: send sRGB with an embedded sRGB profile and let the printer convert. Most online and local print shops accept this.
- Exact path: convert to the printer's CMYK profile (for example FOGRA39). This needs a color management library (LittleCMS through cgo). Do this only if the printer requires it.

## API and Access

- Routes: `/print` (form page), `POST /print/render`, `GET /print/{job}`.
- Secret: not linked anywhere in the UI. Access is checked on the server with an allow list of Spotify user IDs (config value). The URL alone is not the security.
- It uses the same login and the same track store as the grid. Never take the user ID from the client.
- Limit the size inputs on the server (maximum mm, maximum DPI, maximum columns), so one request cannot use all the memory.
- Delete finished files after a fixed time (for example 24 h).

## Cover Cache

- Store the 640 px covers on disk, keyed by the image URL. Spotify image URLs are immutable.
- A repeated render of the same playlist then makes no Spotify calls.

## Steps

1. Layout math in mm and a PNG render at low DPI. Test with A4.
2. 640 px cover fetch and disk cache.
3. PDF output with placed images.
4. The form next to the grid, with a live preview and the effective DPI warning.
5. TIFF strip output and CMYK, only if the printer needs them.

## Questions for the Printer

1. Which file types do you accept (PDF, PDF/X-1a, PDF/X-4, TIFF, JPEG)?
2. Which resolution do you want for each format (300 DPI, or less for large posters)?
3. RGB with a profile, or CMYK? If CMYK, which profile?
4. How much bleed? Do you want crop marks?
5. Which paper sizes and maximum width (roll width for large posters)?
6. Is there a maximum file size?
