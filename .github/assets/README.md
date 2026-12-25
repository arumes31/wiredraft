# README visuals

All visuals are self-hosted. Keep every file except the walkthrough GIF under 1 MB.

| File | How to regenerate it |
| --- | --- |
| `banner-*.svg`, `features-*.svg`, `how-it-works-*.svg` | Edit the dark file by hand, then create the light file as shown below. |
| `demo.webp` | Run `python scripts/readme-demo.py` (needs Pillow). It cuts the loop from `assets/readme/usage.gif` and the trace screenshot. |
| `assets/readme/usage.gif`, `assets/readme/screenshots/*.png` | Follow the steps at the top of `scripts/readme-media.mjs`. It records the real UI. |
| `.github/social-preview.png` | Run `python3 scripts/render-readme-social.py` (needs Pillow and DejaVu Sans), then upload the file in the repository settings. |

The screenshots show two 12U racks, front and rear. Rack A01 holds a FortiGate 100F HA pair and an Aruba CX 6300M VSF stack. Rack B01 holds Dell PowerEdge servers and an APC Smart-UPS. Cat6 patch panels with rear permanent links join the racks.

## Light and dark SVG files

The two files of a pair differ only in the `<style id="palette">` line. After you edit a dark file, run this from `.github/assets`:

```sh
for name in banner features how-it-works; do
  palette="$(grep 'id="palette"' "$name-light.svg")"
  awk -v palette="$palette" '/id="palette"/ { print palette; next } 1' "$name-dark.svg" > "$name.tmp" && mv "$name.tmp" "$name-light.svg"
done
```

## Rules for the SVG files

- Take the colors and the logo from `web/static/css/styles.css` and `web/static/favicon.svg`.
- Use the system font stack. Do not load fonts, scripts, or images.
- Animate only `opacity`, `transform`, and `stroke-dashoffset`. Play the intro once. Loop only background motion, in 4 to 12 seconds.
- Keep the `prefers-reduced-motion` rule. The image must look complete without animation.
- Check both color schemes, reduced motion, and a 390 px wide screen before you commit.
