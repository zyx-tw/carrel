# /// script
# requires-python = ">=3.11"
# dependencies = ["fonttools[woff]==4.60.1"]
# ///
"""Cut the Noto Sans TC subset the site's pages load (#1871).

The pages' Chinese is the zh-TW table (internal/carrel/web/zh-TW.json) and
the few pages written in Chinese (auth.go, console.go). The subset holds
printable ASCII and every character those use, so no glyph of a page falls
back to another font. Run it after a change to the table:

    uv run scripts/noto-subset.py NotoSansTC-VariableFont_wght.ttf

The source is Google Fonts' variable Noto Sans TC (SIL OFL 1.1). It writes
web/fonts/noto-sans-tc.woff2 and web/fonts/noto-sans-tc.txt, the characters
in it, which a test checks the table against.
"""

import json
import pathlib
import sys

from fontTools import subset
from fontTools.varLib import instancer

ROOT = pathlib.Path(__file__).resolve().parent.parent / "internal" / "carrel"


def characters() -> str:
    text = "".join(json.loads((ROOT / "web" / "zh-TW.json").read_text()).values())
    for name in ("auth.go", "console.go", "i18n.go"):
        text += (ROOT / name).read_text()
    wide = {c for c in text if ord(c) > 0x7E}
    return "".join(sorted(wide | {chr(c) for c in range(0x20, 0x7F)}))


def main() -> None:
    if len(sys.argv) != 2:
        sys.exit("usage: noto-subset.py NotoSansTC-VariableFont_wght.ttf")
    chars = characters()
    options = subset.Options()
    options.flavor = "woff2"
    options.layout_features = ["*"]
    font = subset.load_font(sys.argv[1], options)
    cutter = subset.Subsetter(options)
    cutter.populate(text=chars)
    cutter.subset(font)
    # The pages use weights 400 to 600; the rest of the axis is weight to carry.
    font = instancer.instantiateVariableFont(font, {"wght": (400, 600)})
    font.flavor = "woff2"
    font.save(ROOT / "web" / "fonts" / "noto-sans-tc.woff2")
    (ROOT / "web" / "fonts" / "noto-sans-tc.txt").write_text(chars + "\n")


if __name__ == "__main__":
    main()
