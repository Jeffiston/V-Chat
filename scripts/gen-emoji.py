#!/usr/bin/env python3
"""Generate web/static/emoji-data.js from Unicode data.

    curl -sSfL -o emoji-test.txt https://unicode.org/Public/emoji/16.0/emoji-test.txt
    npm pack cldr-annotations-full cldr-annotations-derived-full   # then untar both
    python3 -I scripts/gen-emoji.py emoji-test.txt \
        cldr-annotations-full/.../annotations/en/annotations.json \
        cldr-annotations-derived-full/.../annotationsDerived/en/annotations.json \
        web/static/emoji-data.js

Keeps fully-qualified emoji without skin-tone variants, in WhatsApp's
categories and Unicode's sub-groups, with CLDR search keywords ("smile",
"kiss"...) and the Emoji version of each, so the UI can hide emoji the
PC's font cannot draw.
"""
import json
import re
import sys

CATEGORIES = [  # key, label, tab icon, Unicode groups
    ("people", "Smileys & People", "😀", ["Smileys & Emotion", "People & Body"]),
    ("nature", "Animals & Nature", "🐻", ["Animals & Nature"]),
    ("food", "Food & Drink", "🍔", ["Food & Drink"]),
    ("activity", "Activity", "⚽", ["Activities"]),
    ("travel", "Travel & Places", "🚗", ["Travel & Places"]),
    ("objects", "Objects", "💡", ["Objects"]),
    ("symbols", "Symbols", "🔣", ["Symbols"]),
    ("flags", "Flags", "🏁", ["Flags"]),
]
SKIN_TONES = {0x1F3FB, 0x1F3FC, 0x1F3FD, 0x1F3FE, 0x1F3FF}
SUBGROUP_LABELS = {
    "face-smiling": "Smiling", "face-affection": "Love", "face-tongue": "Tongue", "face-hand": "Hands on face",
    "face-neutral-skeptical": "Neutral & skeptical", "face-sleepy": "Sleepy", "face-unwell": "Unwell",
    "face-hat": "Hats", "face-glasses": "Glasses", "face-concerned": "Worried & sad", "face-negative": "Angry",
    "face-costume": "Costumes", "cat-face": "Cats", "monkey-face": "Monkeys", "heart": "Hearts", "emotion": "Emotions",
    "hand-fingers-open": "Hands", "hand-fingers-partial": "Hand signs", "hand-single-finger": "Pointing",
    "hand-fingers-closed": "Fists", "hands": "Two hands", "hand-prop": "Writing & nails", "body-parts": "Body",
    "person": "People", "person-gesture": "Gestures", "person-role": "Jobs & roles", "person-fantasy": "Fantasy",
    "person-activity": "Activities", "person-sport": "Sports", "person-resting": "Resting", "family": "Couples & families",
    "person-symbol": "Silhouettes", "animal-mammal": "Mammals", "animal-bird": "Birds", "animal-amphibian": "Amphibians",
    "animal-reptile": "Reptiles", "animal-marine": "Sea life", "animal-bug": "Bugs", "plant-flower": "Flowers",
    "plant-other": "Plants", "food-fruit": "Fruit", "food-vegetable": "Vegetables", "food-prepared": "Meals",
    "food-asian": "Asian food", "food-marine": "Seafood", "food-sweet": "Sweets", "drink": "Drinks", "dishware": "Dishes",
    "place-map": "Maps", "place-geographic": "Nature places", "place-building": "Buildings", "place-religious": "Religious",
    "place-other": "Places", "transport-ground": "Ground transport", "transport-water": "Boats", "transport-air": "Air & space",
    "hotel": "Hotel", "time": "Time", "sky & weather": "Sky & weather", "event": "Events", "award-medal": "Awards",
    "sport": "Sports", "game": "Games", "arts & crafts": "Arts & crafts", "clothing": "Clothing", "sound": "Sound",
    "music": "Music", "musical-instrument": "Instruments", "phone": "Phones", "computer": "Computers",
    "light & video": "Light & video", "book-paper": "Books & paper", "money": "Money", "mail": "Mail",
    "writing": "Writing", "office": "Office", "lock": "Locks", "tool": "Tools", "science": "Science",
    "medical": "Medical", "household": "Household", "other-object": "Other objects", "transport-sign": "Signs",
    "warning": "Warnings", "arrow": "Arrows", "religion": "Religion", "zodiac": "Zodiac", "av-symbol": "Media controls",
    "gender": "Gender", "math": "Math", "punctuation": "Punctuation", "currency": "Currency", "other-symbol": "Other symbols",
    "keycap": "Keycaps", "alphanum": "Letters & numbers", "geometric": "Shapes", "flag": "Flags",
    "country-flag": "Countries", "subdivision-flag": "Regions",
}
WORD = re.compile(r"[a-z0-9]+")


def subgroup_label(sg):
    return SUBGROUP_LABELS.get(sg, sg.replace("-", " ").capitalize())


def load_keywords(paths):
    kw = {}
    for p in paths:
        data = json.load(open(p, encoding="utf-8"))
        node = data.get("annotations") or data.get("annotationsDerived")
        kw.update(node["annotations"])
    return kw


def keywords_for(emoji, name, kw):
    entry = kw.get(emoji) or kw.get(emoji.replace("\ufe0f", "")) or {}
    name_words = set(WORD.findall(name.lower()))
    words = []
    for phrase in entry.get("default", []):
        for w in WORD.findall(phrase.lower()):
            if w not in name_words and w not in words:
                words.append(w)
    return " ".join(words)


LINE = re.compile(r"^([0-9A-F ]+?)\s*;\s*([\w-]+)\s*#\s*(\S+)\s+E(\d+\.\d+)\s+(.+)$")


def main(src, annotation_files, dst):
    kw = load_keywords(annotation_files)
    group = subgroup = None
    by_group = {}
    for raw in open(src, encoding="utf-8"):
        raw = raw.rstrip("\n")
        if raw.startswith("# group:"):
            group = raw.split(":", 1)[1].strip()
            continue
        if raw.startswith("# subgroup:"):
            subgroup = raw.split(":", 1)[1].strip()
            continue
        m = LINE.match(raw)
        if not m or m.group(2) != "fully-qualified":
            continue
        cps = [int(c, 16) for c in m.group(1).split()]
        if group == "Component" or SKIN_TONES & set(cps):
            continue
        emoji = "".join(chr(c) for c in cps)
        if emoji != m.group(3):
            continue
        by_group.setdefault(group, []).append((emoji, m.group(5).strip(), m.group(4), len(cps), subgroup))

    versions = sorted({e[2] for es in by_group.values() for e in es}, key=lambda v: tuple(map(int, v.split("."))))
    # A colourful single-code-point representative per version (for the
    # runtime "can this PC draw it?" check), preferring faces and animals.
    probe = {}
    for g in ["Smileys & Emotion", "Animals & Nature", "Food & Drink", "People & Body", "Objects", "Activities", "Travel & Places"]:
        for emoji, _, ver, n, _ in by_group.get(g, []):
            if n == 1 and ver not in probe:
                probe[ver] = emoji
    for es in by_group.values():  # versions with only sequences
        for emoji, _, ver, _, _ in es:
            probe.setdefault(ver, emoji)

    cats = []
    longest = 0
    with_kw = 0
    for key, label, icon, groups in CATEGORIES:
        subs = []
        for g in groups:
            for emoji, name, ver, _, sg in by_group.get(g, []):
                words = keywords_for(emoji, name, kw)
                with_kw += bool(words)
                if not subs or subs[-1]["label"] != subgroup_label(sg):
                    subs.append({"label": subgroup_label(sg), "emoji": []})
                subs[-1]["emoji"].append([emoji, name, versions.index(ver), words])
                longest = max(longest, len(emoji.encode("utf-8")))
        cats.append({"key": key, "label": label, "icon": icon, "groups": subs})

    with open(dst, "w", encoding="utf-8") as out:
        out.write("// Generated by scripts/gen-emoji.py from Unicode emoji-test.txt and CLDR annotations\n")
        out.write("// (Unicode License v3). Do not edit.\n")
        out.write("export const VERSIONS = " + json.dumps(versions) + ";\n")
        out.write("export const PROBES = " + json.dumps([probe[v] for v in versions], ensure_ascii=False) + ";\n")
        out.write("export const CATEGORIES = [\n")
        for c in cats:
            out.write("  " + json.dumps(c, ensure_ascii=False, separators=(",", ":")) + ",\n")
        out.write("];\n")
    total = sum(len(g["emoji"]) for c in cats for g in c["groups"])
    groups = sum(len(c["groups"]) for c in cats)
    print(f"{total} emoji ({with_kw} with keywords) in {len(cats)} categories / {groups} groups, "
          f"versions {versions[0]}..{versions[-1]}, longest {longest} bytes")


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2:-1], sys.argv[-1])
