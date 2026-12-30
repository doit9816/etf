"""Build all ETF icon sizes. Run with Python 3, Pillow and MinGW windres."""
from pathlib import Path
import subprocess

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parents[1]


def logo():
    # The sidebar mark uses a 40-unit grid.
    scale = 64
    image = Image.new("RGBA", (40 * scale, 40 * scale))
    draw = ImageDraw.Draw(image)

    def points(*coords):
        return tuple(v * scale for v in coords)

    draw.rounded_rectangle(points(1, 1, 39, 39), 12 * scale, fill="#3166F5")
    draw.polygon(points(7, 18, 26, 8, 22, 14, 32, 14, 14, 24, 18, 18), fill="white")
    draw.polygon(points(10, 27, 28, 19, 18, 32, 19, 27), fill="#9CF7E8")
    return image.resize((1024, 1024), Image.Resampling.LANCZOS)


if __name__ == "__main__":
    mark = logo()
    mark.resize((80, 80), Image.Resampling.LANCZOS).save(ROOT / "core/desktop/brand.png")
    mark.save(ROOT / "gui/etf.ico", sizes=[(n, n) for n in (16, 20, 24, 32, 40, 48, 64, 128, 256)])
    mark.save(ROOT / "packaging/etf.icns")
    subprocess.run(["windres", "-F", "pe-x86-64", "-i", "walk.rc", "-O", "coff",
                    "-o", "rsrc.syso"], cwd=ROOT / "gui", check=True)
