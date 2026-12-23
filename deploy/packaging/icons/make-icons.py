#!/usr/bin/env python3
"""Redraws every icon Marrow ships from the logo, web/src/assets/marrow-logo.webp.

    python3 deploy/packaging/icons/make-icons.py

Needs Pillow, and only here, never in a build. Run it from the repository
root and commit what it writes:

    deploy/packaging/icons/marrow.png    Linux app menu
    deploy/packaging/icons/marrow.ico    Windows program and installer
    deploy/packaging/icons/marrow.icns   Mac app
    internal/desktop/icons/tray.png, tray.ico   notification area icon
    internal/desktop/icons/tray-template.png    Mac menu bar (tinted by macOS)
    web/public/favicon.png, apple-touch-icon.png  browser tab and phone home screen

The icon is the ribbon mark alone (no wordmark) on a dark rounded square, so
the pale glass shows on light and dark desktops alike.
"""
import pathlib

from PIL import Image, ImageChops, ImageDraw

LOGO = "web/src/assets/marrow-logo.webp"
WORDMARK_TOP = 0.645  # the mark sits above this fraction of the logo's height
S = 1024


def mark():
    """The ribbon mark, cropped tight, with the wordmark left behind."""
    logo = Image.open(LOGO).convert("RGBA")
    top = logo.crop((0, 0, logo.width, int(logo.height * WORDMARK_TOP)))
    return top.crop(top.getchannel("A").point(lambda a: 255 if a > 8 else 0).getbbox())


def fit(img, box):
    """img scaled to fit a box x box square, centred on a clear canvas."""
    scale = box / max(img.size)
    img = img.resize((round(img.width * scale), round(img.height * scale)), Image.LANCZOS)
    out = Image.new("RGBA", (box, box), (0, 0, 0, 0))
    out.alpha_composite(img, ((box - img.width) // 2, (box - img.height) // 2))
    return out


def app_icon(m, margin, fill=0.74):
    """The mark on a dark rounded square. margin is the clear border, as a fraction."""
    side = round(S * (1 - 2 * margin))
    off = (S - side) // 2
    grad = Image.new("RGBA", (1, side))
    for y in range(side):
        t = y / (side - 1)
        grad.putpixel((0, y), (round(27 - 17 * t), round(40 - 24 * t), round(54 - 30 * t), 255))
    grad = grad.resize((side, side))
    mask = Image.new("L", (side * 4, side * 4), 0)
    ImageDraw.Draw(mask).rounded_rectangle((0, 0, side * 4 - 1, side * 4 - 1), radius=side * 4 * 0.225, fill=255)
    grad.putalpha(mask.resize((side, side), Image.LANCZOS))
    out = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    out.alpha_composite(grad, (off, off))
    inner = round(side * fill)
    out.alpha_composite(fit(m, inner), ((S - inner) // 2, (S - inner) // 2))
    return out


def template(m, size=44):
    """The mark's outline in solid black: 22 points at 2x for the Mac menu bar."""
    shape = fit(m, 512).getchannel("A").point(lambda a: min(255, a * 3))
    shape = shape.resize((size, size), Image.LANCZOS)
    out = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    out.putalpha(ImageChops.lighter(shape, Image.new("L", (size, size), 0)))
    return out


def main():
    pack = pathlib.Path("deploy/packaging/icons")
    tray = pathlib.Path("internal/desktop/icons")
    m = mark()
    full = app_icon(m, 0.03)  # Windows and Linux: nearly edge to edge
    mac = app_icon(m, 0.098)  # Mac icons keep a clear border
    small = app_icon(m, 0.0, fill=0.86)  # at 16 pixels every pixel counts

    full.resize((256, 256), Image.LANCZOS).save(pack / "marrow.png", optimize=True)
    full.save(pack / "marrow.ico", sizes=[(s, s) for s in (16, 20, 24, 32, 40, 48, 64, 128, 256)])
    mac.save(pack / "marrow.icns")
    small.resize((64, 64), Image.LANCZOS).save(tray / "tray.png", optimize=True)
    small.save(tray / "tray.ico", sizes=[(s, s) for s in (16, 20, 24, 32, 48)])
    template(m).save(tray / "tray-template.png", optimize=True)
    web = pathlib.Path("web/public")
    small.resize((96, 96), Image.LANCZOS).save(web / "favicon.png", optimize=True)
    # Phones round the corners themselves, so this one is a full square.
    square = Image.new("RGBA", (S, S), (16, 25, 36, 255))
    square.alpha_composite(app_icon(m, 0.0))
    square.convert("RGB").resize((180, 180), Image.LANCZOS).save(web / "apple-touch-icon.png", optimize=True)


if __name__ == "__main__":
    main()
