# iOS App Store and Home Screen icons

Both appearances use the official Reliant mark from `frontends/web/public/favicon.svg`, centered at 75% of the canvas width. The light icon has an opaque white background and the dark icon has an opaque black background. The images have no corner mask; iOS supplies it. Expo maps `ios.icon.light` and `ios.icon.dark` in `app.json` to the universal iOS AppIcon asset catalog.

Reproduce from the repository root with ImageMagick (not a build dependency):

```sh
for mode in light dark; do
  case "$mode" in light) bg=white ;; dark) bg=black ;; esac
  magick -background none -density 144 frontends/web/public/favicon.svg \
    -resize 768x768 -gravity center -background "$bg" -extent 1024x1024 \
    -alpha remove -alpha off -colorspace sRGB -strip \
    "PNG24:frontends/mobile/assets/icons/ios-$mode.png"
done
```
