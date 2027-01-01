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

`reliant-mark.png` uses the same official mark, cropped to its visible bounds
and exported with transparency for the native sign-in header:

```sh
magick -background none -density 144 frontends/web/public/favicon.svg \
  -trim +repage -resize 360x PNG32:frontends/mobile/assets/icons/reliant-mark.png
```

`apple-mark.png` is Apple's "Left-aligned, Black, Medium" Sign in with Apple logo
from [Apple Design Resources](https://developer.apple.com/design/resources/), rendered
at 3x for the 49pt button with its padding kept and its white backing left out.
Apple licenses it only for a Sign in with Apple button; do not crop or redraw it.

The other sign-in provider marks come from [Google Identity](https://developers.google.com/static/identity/images/g-logo.png)
and [GitHub Primer Octicons](https://github.com/primer/octicons/blob/main/icons/mark-github-16.svg)
(the latter under [MIT](https://github.com/primer/octicons/blob/main/LICENSE)).
They are only used to identify the corresponding sign-in options.
