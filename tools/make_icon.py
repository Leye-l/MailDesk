"""Rebuild the original paper-plane icon and x64 resources, from the V3 root:
    python -m pip install Pillow==12.3.0
    python tools/make_icon.py
This is a build-only step. A normal Go build uses the checked-in syso.
"""

import subprocess
from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parents[1]
ICO = ROOT / "tools" / "MailDesk.ico"
SIZES = (16, 20, 24, 28, 32, 40, 48, 64, 96, 128, 256)


def artwork():
    # Coordinates on the same 40 x 40 grid as the web mark. The 1px gutter,
    # large white wing and high-contrast tail read clearly at tray scale.
    scale = 40
    edge = 40 * scale
    im = Image.new("RGBA", (edge, edge))
    draw = ImageDraw.Draw(im)

    def xy(x, y):
        return round(x * scale), round(y * scale)

    draw.rounded_rectangle(
        (xy(0.7, 0.7), xy(39.3, 39.3)), radius=11.6 * scale, fill="#126653"
    )
    draw.polygon(
        [
            xy(5.1, 15.9),
            xy(34.1, 7.7),
            xy(26.9, 32.8),
            xy(18.9, 25.2),
            xy(12.8, 29.5),
            xy(14.5, 20.5),
        ],
        fill="#ffffff",
    )
    draw.polygon(
        [xy(12.8, 29.5), xy(14.5, 20.5), xy(31.3, 10.1), xy(18.9, 25.2)], fill="#66c9ac"
    )
    draw.polygon([xy(12.8, 29.5), xy(17.2, 23.6), xy(18.9, 25.2)], fill="#30a588")
    return im


def main():
    source = artwork()
    layers = [source.resize((n, n), Image.Resampling.LANCZOS) for n in SIZES]
    layers[-1].save(
        ICO, format="ICO", sizes=[im.size for im in layers], append_images=layers[:-1]
    )
    with Image.open(ICO) as icon:
        assert icon.ico.sizes() == {(n, n) for n in SIZES}
    subprocess.run(
        [
            "go",
            "run",
            "github.com/tc-hib/go-winres@v0.3.3",
            "make",
            "--in",
            "tools/winres.json",
            "--arch",
            "amd64",
            "--out",
            "app/desktop",
        ],
        cwd=ROOT,
        check=True,
    )


if __name__ == "__main__":
    main()
