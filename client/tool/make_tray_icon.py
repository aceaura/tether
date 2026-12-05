"""Generate tether tray icons (base + 3 status dots + ico). Run: PYENV_VERSION=3.12.10 python client/tool/make_tray_icon.py"""
import os
from PIL import Image, ImageDraw

OUT = os.path.join(os.path.dirname(__file__), "..", "assets", "tray")
S = 128  # supersample
BG = (10, 46, 56, 255)
EDGE = (21, 94, 110, 255)
CYAN = (34, 211, 238, 255)
DOTS = {"green": (52, 211, 153, 255), "grey": (115, 135, 163, 255), "red": (251, 113, 133, 255)}


def base():
    img = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    d.rounded_rectangle([4, 4, S - 5, S - 5], radius=28, fill=BG, outline=EDGE, width=6)
    # chain-link glyph: two interlocked rounded-rect outlines on the diagonal
    d.rounded_rectangle([30, 44, 74, 88], radius=20, outline=CYAN, width=10)
    d.rounded_rectangle([54, 40, 98, 84], radius=20, outline=CYAN, width=10)
    # knock out the overlap so the links read as interlocked
    d.rounded_rectangle([54, 44, 74, 64], radius=10, fill=BG)
    d.rounded_rectangle([58, 48, 74, 64], radius=8, outline=CYAN, width=6)
    return img


def with_dot(img, color):
    out = img.copy()
    d = ImageDraw.Draw(out)
    d.ellipse([S - 40, S - 40, S - 8, S - 8], fill=(7, 13, 24, 255))
    d.ellipse([S - 36, S - 36, S - 12, S - 12], fill=color)
    return out


def main():
    os.makedirs(OUT, exist_ok=True)
    b = base()
    b.resize((32, 32), Image.LANCZOS).save(os.path.join(OUT, "tray.png"))
    for name, color in DOTS.items():
        with_dot(b, color).resize((32, 32), Image.LANCZOS).save(os.path.join(OUT, f"tray-{name}.png"))
    b.resize((48, 48), Image.LANCZOS).save(os.path.join(OUT, "tray.ico"), format="ICO", sizes=[(16, 16), (32, 32), (48, 48)])
    print("icons written:", sorted(os.listdir(OUT)))


if __name__ == "__main__":
    main()