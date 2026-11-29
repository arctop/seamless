#!/usr/bin/env python3
"""build.py: site-src/ -> the new landing (plan one-sky)

    python3 site-src/build.py --out site-src/.out   # a complete preview tree (make site-build)
    python3 site-src/build.py --check               # compare with what is committed under docs/
    python3 site-src/build.py --publish             # write the published set into docs/ (cutover only)

Python 3.9+, standard library only. Every input is found by where it lies (see
README.md beside this file), so a step adds a file in the right folder and never
edits this script. Nothing here reads the clock, the network or the environment,
so two builds of the same tree are byte-identical.
"""
import hashlib
import html
import json
import os
import posixpath
import re
import shutil
import sys
from datetime import datetime, timezone
from html.parser import HTMLParser
from urllib.parse import urljoin

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
CORPUS = os.path.join(ROOT, "scripts", "example", "corpus")
CHANGELOG = os.path.join(ROOT, "docs-src", "changelog.md")
SITE_URL = "https://thereisnospoon.org/"
MARKER = ".site-build"

# The truth vocabulary: the attribute value, then the words a visitor reads.
TRUTH = {
    "recorded": "recorded",
    "real-file": "real file",
    "live": "running in your browser",
    "illustration": "illustration",
}
# w/base.css, the first paint, in this order; then w/worlds.css: each world's
# css/worlds/<id>.css in world order, then these.
FIRST_PAINT = ["tokens", "base", "document", "hud", "prompt", "stage"]
AFTER_WORLDS = ["long", "return"]
# The long version, in this order; any other landing/long/*.html follows by name.
LONG_ORDER = ["compare", "keys", "faq", "colophon"]
# The sky's bands, one per memory kind, top to bottom (senses note, star colors).
KINDS = ["constraint", "convention", "decision", "gotcha", "runbook", "protocol", "reference", "refuted", "stage"]
# What may wake a module under js/extras/ (mechanics, section 3).
TRIGGERS = {"load", "store", "link", "hello", "call"}
TRIGGER_ARGS = {"world", "key", "event"}
FRONTMATTER = {"id": True, "title": True, "order": True, "enter": False, "client": False}
ENTER = {"seam", "seamless"}
# The frontmatter keys the build writes onto the world's <section> as data-<key>,
# so the page reads them without a partial restating them (CONTRACTS.md, 2.2).
SECTION_FM = ["title", "enter", "client"]
START_TAG = re.compile(r"""<section\b(?:[^>"']|"[^"]*"|'[^']*')*>""", re.I)
# night.exhibit: a memory beside the briefing whose first constraint line it is.
# The date is the day the corpus was copied (scripts/example/page.html); the
# build checks that briefing.txt carries it.
EXHIBIT_MEMORY = "zsh-equals-expansion-breaks-bare-double-equals"
EXHIBIT_BRIEFED = "2026-11-20"
CUT = "[…]"
MONTHS = ["January", "February", "March", "April", "May", "June", "July", "August",
          "September", "October", "November", "December"]
VOID = {"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr"}
NAME = re.compile(r"^[a-z][a-z0-9-]*$")
BEAT = re.compile(r"^([a-z][a-z0-9-]*)\.([a-z][a-z0-9-]*)$")
MARK = re.compile(r"\{\{([A-Za-z_]+)(?::([^{}\s]+))?\}\}")
IMPORT = re.compile(r"""^\s*(?:import\s*(?:[^'"();]*?\bfrom\s*)?|export\s+[^'"();]*?\bfrom\s*)["'](w/[^"']+)["']""", re.M)
BARE = re.compile(r"""\bimport\s*\(\s*["'](w/[^"']+)["']""")


class Problems(Exception):
    pass


class Build:
    """One build of one source tree. preview=True adds the preview-only inputs
    (names that begin with _, and everything under lab/)."""

    def __init__(self, src, preview):
        self.src = src
        self.preview = preview
        self.problems = []
        self.out = {}      # site-relative path -> bytes
        self.hashes = {}   # w-relative path -> 8 hex
        self.only_preview = set()
        self.pending = []  # (site path, source parts, preview only): HTML resolved last

    # ------------------------------------------------------------------ util
    def fail(self, path, line, msg):
        where = display(path)
        self.problems.append("%s:%d: %s" % (where, line, msg) if line else "%s: %s" % (where, msg))

    def p(self, *parts):
        return os.path.join(self.src, *parts)

    def read(self, *parts):
        with open(self.p(*parts), encoding="utf-8") as f:
            return f.read()

    def listing(self, sub, exts=None):
        """files under sub, as posix paths relative to sub, sorted; dotfiles
        never, preview-only names only in a preview build"""
        top = self.p(sub)
        found = []
        if not os.path.isdir(top):
            return found
        for root, dirs, files in os.walk(top):
            dirs[:] = sorted(d for d in dirs if not d.startswith("."))
            for name in sorted(files):
                if name.startswith("."):
                    continue
                rel = posixpath.join(*os.path.relpath(os.path.join(root, name), top).split(os.sep))
                if exts and not rel.endswith(exts):
                    continue
                if preview_only(rel) and not self.preview:
                    continue
                found.append(rel)
        return sorted(found)

    def emit(self, site_path, data, preview=False):
        if isinstance(data, str):
            data = data.encode("utf-8")
        if site_path in self.out:
            self.fail(self.p(), 0, "two inputs write %s" % site_path)
        self.out[site_path] = data
        if preview:
            self.only_preview.add(site_path)
        if site_path.startswith("static/w/"):
            self.hashes[site_path[len("static/w/"):]] = hashlib.sha256(data).hexdigest()[:8]

    def url(self, doc, w_path, for_map=False):
        """the stamped URL of static/w/<w_path> as seen from the document at doc"""
        h = self.hashes.get(w_path)
        if h is None:
            return None
        rel = posixpath.relpath("static/w/" + w_path, posixpath.dirname(doc) or ".")
        if for_map and not rel.startswith("../"):
            rel = "./" + rel
        return "%s?v=%s" % (rel, h)

    # ------------------------------------------------------------------ run
    def run(self):
        if not os.path.isdir(self.src):
            raise Problems(["%s: no such source tree" % display(self.src)])
        self.worlds = self.load_worlds()
        self.ids = [w["id"] for w in self.worlds]
        self.passthrough()
        self.data()
        self.styles()
        self.shaders()
        self.extras()
        self.modules()
        self.documents()
        if self.problems:
            raise Problems(self.problems)
        return self.out

    # ------------------------------------------------------------------ worlds
    def load_worlds(self):
        worlds, seen_order = [], {}
        for rel in self.listing("landing/worlds", (".html",)):
            if "/" in rel or rel.startswith("_"):
                continue        # a _name.html beside the worlds is a template, never a world
            path = self.p("landing/worlds", rel)
            m = re.match(r"^(\d\d)-([a-z][a-z0-9-]*)\.html$", rel)
            if not m:
                self.fail(path, 0, "a world partial is named NN-<id>.html")
                continue
            text = self.read("landing/worlds", rel)
            fm, body, body_line = self.frontmatter(path, text)
            if fm is None:
                continue
            w = {"path": path, "rel": rel, "text": body, "line0": body_line, "fm": fm,
                 "id": fm.get("id", ""), "title": fm.get("title", ""), "order": fm.get("order", "")}
            if w["id"] != m.group(2):
                self.fail(path, 2, "frontmatter id %r does not match the file name's %r" % (w["id"], m.group(2)))
            if not re.match(r"^\d+$", w["order"]) or int(w["order"]) != int(m.group(1)):
                self.fail(path, 2, "frontmatter order %r does not match the file name's %s" % (w["order"], m.group(1)))
            elif w["order"] in seen_order:
                self.fail(path, 2, "order %s is also %s's" % (w["order"], seen_order[w["order"]]))
            seen_order[w["order"]] = rel
            worlds.append(w)
        worlds.sort(key=lambda w: w["rel"])
        ids = [w["id"] for w in worlds]
        beats = {}
        for w in worlds:
            self.check_world(w, ids, beats)
        return worlds

    def frontmatter(self, path, text):
        m = re.match(r"\A\s*<!--[ \t]*\n(.*?)\n[ \t]*-->[ \t]*\n?", text, re.S)
        if not m:
            self.fail(path, 1, "a world partial opens with a frontmatter comment (id, title, order)")
            return None, text, 1
        fm = {}
        start = text[:m.start(1)].count("\n") + 1
        for n, line in enumerate(m.group(1).split("\n"), start):
            if not line.strip():
                continue
            k, sep, v = line.partition(":")
            k, v = k.strip(), v.strip()
            if not sep or not k:
                self.fail(path, n, "frontmatter lines are key: value")
            elif k not in FRONTMATTER:
                self.fail(path, n, "unknown frontmatter key %r (known: %s)" % (k, ", ".join(FRONTMATTER)))
            elif k in fm:
                self.fail(path, n, "frontmatter key %r twice" % k)
            else:
                fm[k] = v
        for k, required in FRONTMATTER.items():
            if required and not fm.get(k):
                self.fail(path, start, "frontmatter has no %s" % k)
        if fm.get("id") and not NAME.match(fm["id"]):
            self.fail(path, start, "a world id is lowercase letters, digits and hyphens")
        if "enter" in fm and fm["enter"] not in ENTER:
            self.fail(path, start, "enter is seam or seamless, not %r" % fm["enter"])
        body_line = text[:m.end()].count("\n") + 1
        return fm, text[m.end():], body_line

    def check_world(self, w, ids, beats):
        scan = scan_html(w["text"])
        path, off = w["path"], w["line0"] - 1
        sections = [t for t in scan if t.get("data-world") is not None]
        if len(sections) != 1:
            self.fail(path, w["line0"], "a world partial holds exactly one element with data-world, found %d" % len(sections))
        for t in sections:
            if t.tag != "section":
                self.fail(path, t.line + off, "data-world sits on a <section>")
            if t.get("data-world") != w["id"]:
                self.fail(path, t.line + off, "data-world=%r in the partial of %r" % (t.get("data-world"), w["id"]))
            if t.get("id") != w["id"]:
                self.fail(path, t.line + off, "the world's section carries id=%r: a world's id is its anchor" % w["id"])
            for k in SECTION_FM:
                if t.get("data-" + k) is not None:
                    self.fail(path, t.line + off, "data-%s on the world's section comes from the frontmatter's %s; "
                                                  "write it there" % (k, k))
        sessions = {}
        for t in scan:
            s = t.get("data-session")
            if s is None:
                continue
            if not NAME.match(s):
                self.fail(path, t.line + off, "data-session %r is not a name" % s)
            elif s in ids:
                self.fail(path, t.line + off, "data-session %r is a world's id" % s)
            sessions[s] = t.line + off
        for t in scan:
            b = t.get("data-beat")
            if b is None:
                continue
            m = BEAT.match(b)
            if not m:
                self.fail(path, t.line + off, "beat id %r is <prefix>.<name>" % b)
                continue
            if m.group(1) != w["id"] and m.group(1) not in sessions:
                self.fail(path, t.line + off, "beat %s: its prefix is neither the world's id (%s) nor a data-session in this partial"
                          % (b, w["id"]))
            if b in beats:
                self.fail(path, t.line + off, "beat %s is also at %s" % (b, beats[b]))
            else:
                beats[b] = "%s:%d" % (display(path), t.line + off)
            if not (t.get("data-say") or "").strip():
                self.fail(path, t.line + off, "beat %s has no data-say sentence" % b)
        self.check_common(path, scan, off, truth=True, faq=False)

    def check_common(self, path, scan, off, truth, faq):
        for t in scan:
            line = t.line + off
            if truth:
                needs = t.tag == "figure" or "pane" in t.classes or t.get("data-beat") is not None
                tag = t.get("data-truth")
                if needs and tag is None:
                    what = "beat %s" % t.get("data-beat") if t.get("data-beat") else "<%s%s>" % (
                        t.tag, ' class="pane"' if "pane" in t.classes else "")
                    self.fail(path, line, "%s has no data-truth (%s)" % (what, ", ".join(TRUTH)))
                elif tag is not None and tag not in TRUTH:
                    self.fail(path, line, "data-truth=%r is not one of %s" % (tag, ", ".join(TRUTH)))
            if "data-copy" in t.names and t.names[-1] != "data-copy":
                self.fail(path, line, "data-copy must be the last attribute of its element (site-check reads it there)")
            if t.tag == "summary" and not t.names and not faq:
                self.fail(path, line, "a bare <summary> outside the FAQ reads as an FAQ question; give it a class")

    # ------------------------------------------------------------------ passthrough
    def passthrough(self):
        for rel in self.listing("fonts"):
            self.emit("static/w/fonts/" + rel, self.bytes("fonts", rel), preview_only(rel))
        for rel in self.listing("stills"):
            if rel == "manifest.json":
                continue       # stills_check.py's record, never served
            self.emit("static/w/stills/" + rel, self.bytes("stills", rel), preview_only(rel))
        for rel in self.listing("og"):
            if rel == "og.png":
                self.emit("static/og.png", self.bytes("og", rel))
            else:
                self.later_html("og/" + rel, ("og", rel), preview=True)
        if os.path.isfile(self.p("landing", "curl.txt")):
            self.emit("curl.txt", self.bytes("landing", "curl.txt"))
        for rel in self.listing("pages"):
            self.later_html(rel, ("pages", rel), preview=preview_only(rel))
        if self.preview:
            for rel in self.listing("lab"):
                self.later_html("lab/" + rel, ("lab", rel), preview=True)

    def bytes(self, *parts):
        with open(self.p(*parts), "rb") as f:
            return f.read()

    def later_html(self, site_path, parts, preview):
        """HTML is resolved last, once every asset has its hash; the rest is copied"""
        if preview and not self.preview:
            return
        if site_path.endswith(".html"):
            self.pending.append((site_path, parts, preview))
        else:
            self.emit(site_path, self.bytes(*parts), preview)

    # ------------------------------------------------------------------ data
    def data(self):
        corpus = load_corpus(self)
        self.corpus = corpus
        files = [{k: m[k] for k in ("path", "project", "name", "kind", "description", "created", "text")} for m in corpus]
        self.emit("static/w/data/corpus.json", dump({"files": files}))
        self.emit("static/w/data/sky.json", dump(sky(self, corpus)))
        self.emit("static/w/data/since.json", dump({"releases": since(self)}))
        self.emit("static/w/data/board.json", dump({"steps": board(self)}))
        self.exhibit = exhibit(self, corpus)

    # ------------------------------------------------------------------ css
    def styles(self):
        files = self.listing("css", (".css",))
        used = set()
        first = []
        for name in FIRST_PAINT:
            if name + ".css" in files:
                first.append("css/%s.css" % name)
                used.add(name + ".css")
        after = []
        for wid in self.ids:
            rel = "worlds/%s.css" % wid
            if rel in files:
                after.append("css/" + rel)
                used.add(rel)
        for name in AFTER_WORLDS:
            if name + ".css" in files:
                after.append("css/%s.css" % name)
                used.add(name + ".css")
        for rel in files:
            if rel.startswith("worlds/") and rel not in used:
                self.fail(self.p("css", rel), 0, "no world has this id (worlds: %s)" % ", ".join(self.ids))
        self.emit("static/w/base.css", self.css_bundle(first, "base.css"))
        self.emit("static/w/worlds.css", self.css_bundle(after, "worlds.css"))
        for rel in files:
            if rel in used or rel.startswith("worlds/"):
                continue
            if rel in ("base.css", "worlds.css"):
                self.fail(self.p("css", rel), 0, "w/%s is the bundle's own name; rename the file" % rel)
                continue
            self.emit("static/w/" + rel, self.resolve_css("css/" + rel, rel), preview_only(rel))

    def css_bundle(self, rels, out):
        parts = []
        for rel in rels:
            parts.append("/* site-src/%s */\n%s" % (rel, self.resolve_css(rel, out).rstrip("\n")))
        return "\n\n".join(parts) + "\n" if parts else ""

    def resolve_css(self, rel, out):
        """{{asset:<path>}} in a stylesheet, relative to where it is served"""
        text = self.read(*rel.split("/"))

        def one(m):
            if m.group(1) != "asset" or not m.group(2):
                self.fail(self.p(*rel.split("/")), line_of(text, m.start()), "a stylesheet takes only {{asset:<path>}}")
                return m.group(0)
            h = self.hashes.get(m.group(2))
            if h is None:
                self.fail(self.p(*rel.split("/")), line_of(text, m.start()), "no asset w/%s (fonts and stills only)" % m.group(2))
                return m.group(0)
            return "%s?v=%s" % (posixpath.relpath(m.group(2), posixpath.dirname(out) or "."), h)

        return MARK.sub(one, text)

    # ------------------------------------------------------------------ glsl
    def shaders(self):
        found = {}
        for rel in self.listing("glsl", (".glsl", ".frag", ".vert")):
            if rel.startswith("worlds/"):
                wid = posixpath.splitext(rel[len("worlds/"):])[0]
                if wid not in self.ids:
                    self.fail(self.p("glsl", rel), 0, "no world has this id (worlds: %s)" % ", ".join(self.ids))
            found[rel] = self.read("glsl", *rel.split("/"))
        lines = ["// GENERATED by site-src/build.py from site-src/glsl/. Do not edit.",
                 "export default Object.freeze({"]
        for rel in sorted(found):
            lines.append("  %s: %s," % (json.dumps(rel), json.dumps(found[rel], ensure_ascii=False)))
        lines.append("});")
        self.emit("static/w/shaders.js", "\n".join(lines) + "\n")

    # ------------------------------------------------------------------ extras
    def extras(self):
        rows = []
        for rel in self.listing("js/extras", (".js",)):
            path = self.p("js/extras", rel)
            name = rel[:-3]
            when, cond = self.extra_header(path, self.read("js/extras", *rel.split("/")))
            if when is None:
                continue
            rows.append((name, when, cond))
        lines = ["// GENERATED by site-src/build.py from the // when: and // if: lines of",
                 "// site-src/js/extras/*.js. Do not edit: add, change or delete the extra.",
                 "export default Object.freeze(["]
        for name, when, cond in rows:
            lines.append("  Object.freeze({ name: %s, when: Object.freeze(%s), test: () => (%s), load: () => import(%s) })," % (
                json.dumps(name), json.dumps(when), cond or "true", json.dumps("w/extras/" + name)))
        lines.append("]);")
        self.emit("static/w/extras.js", "\n".join(lines) + "\n")
        self.extra_names = [r[0] for r in rows]

    def extra_header(self, path, text):
        when, cond, when_line = None, None, 0
        for n, line in enumerate(text.split("\n"), 1):
            s = line.strip()
            if not s:
                continue
            if not s.startswith("//"):
                break     # the opening comment lines end at the first line of code
            body = s[2:].strip()
            if body.startswith("when:"):
                if when is not None:
                    self.fail(path, n, "a second // when: line (list several triggers on one, separated by commas)")
                    continue
                when, when_line = [], n
                for trig in [x.strip() for x in body[5:].split(",")]:
                    problem = self.trigger_problem(trig)
                    if problem:
                        self.fail(path, n, problem)
                    else:
                        when.append(trig)
            elif body.startswith("if:"):
                cond = body[3:].strip()
                if not cond:
                    self.fail(path, n, "// if: needs one JavaScript expression")
        if when is None:
            self.fail(path, 0, "an extra opens with a // when: <trigger> line (load, store, link, hello, "
                               "world:<id>, key:<chord>, event:<name> or call)")
            return None, None
        if not when:
            self.fail(path, when_line, "// when: names no trigger")
        return when, cond

    def trigger_problem(self, trig):
        if trig in TRIGGERS:
            return None
        kind, sep, arg = trig.partition(":")
        if not sep or kind not in TRIGGER_ARGS:
            return "unknown trigger %r (load, store, link, hello, world:<id>, key:<chord>, event:<name>, call)" % trig
        if not arg or re.search(r"\s", arg):
            return "trigger %r needs its %s" % (trig, {"world": "id", "key": "chord", "event": "name"}[kind])
        if kind == "world" and arg not in self.ids:
            return "trigger %r: no world has that id (worlds: %s)" % (trig, ", ".join(self.ids))
        if kind == "event" and not re.match(r"^[a-z][a-z0-9]*$", arg):
            return "trigger %r: a window event name is lowercase letters and digits" % trig
        return None

    # ------------------------------------------------------------------ js
    def modules(self):
        self.boot = ""
        self.module_files = {}
        for rel in self.listing("js", (".js",)):
            if rel == "boot.js":
                self.boot = self.read("js", "boot.js").rstrip("\n")
                if re.search(r"</script", self.boot, re.I):
                    self.fail(self.p("js", "boot.js"), 0, "boot.js is inlined into a <script>; it may not contain </script")
                continue
            for owned in ("worlds/", "audio/"):
                if rel.startswith(owned) and rel[len(owned):-3] not in self.ids:
                    self.fail(self.p("js", rel), 0, "no world has this id (worlds: %s)" % ", ".join(self.ids))
            if rel in ("extras.js", "shaders.js"):
                self.fail(self.p("js", rel), 0, "w/%s is generated by the build; rename the file" % rel)
                continue
            text = self.read("js", *rel.split("/"))
            self.module_files[rel] = text
            self.emit("static/w/" + rel, text, preview_only(rel))
        known = {"w/" + r[:-3] for r in self.module_files} | {"w/extras", "w/shaders"}
        known |= {"w/" + p for p in self.hashes}
        self.static_imports = {}
        for rel, text in sorted(self.module_files.items()):
            spec = "w/" + rel[:-3]
            deps = []
            for m in IMPORT.finditer(text):
                dep = m.group(1)
                if dep not in known:
                    self.fail(self.p("js", rel), line_of(text, m.start(1)), "imports %s, which the build does not make" % dep)
                    continue
                if dep.startswith("w/extras/") and not spec.startswith("w/extras/"):
                    self.fail(self.p("js", rel), line_of(text, m.start(1)),
                              "imports the extra %s statically; extras start themselves or come through core.extra(name)" % dep)
                deps.append(dep)
            for m in BARE.finditer(text):
                if m.group(1) not in known:
                    self.fail(self.p("js", rel), line_of(text, m.start(1)), "imports %s, which the build does not make" % m.group(1))
            self.static_imports[spec] = deps
        if "w/core" not in self.static_imports:
            self.fail(self.p("js"), 0, "there is no js/core.js")

    def import_map(self, doc):
        entries = {}
        for w_path in sorted(self.hashes):
            key = "w/" + (w_path[:-3] if w_path.endswith(".js") else w_path)
            entries[key] = self.url(doc, w_path, for_map=True)
        body = json.dumps({"imports": entries}, indent=1, sort_keys=True, ensure_ascii=False)
        return '<script type="importmap">\n%s\n</script>' % body

    def preload(self, doc):
        order, seen, queue = [], set(), ["w/core"]
        while queue:
            spec = queue.pop(0)
            if spec in seen:
                continue
            seen.add(spec)
            order.append(spec)
            queue.extend(sorted(d for d in self.static_imports.get(spec, []) if not d.startswith("w/extras/")))
        links = []
        for spec in order:
            if spec.startswith("w/extras/") or spec[2:] + ".js" not in self.hashes:
                continue
            links.append('<link rel="modulepreload" href="%s">' % self.url(doc, spec[2:] + ".js"))
        return "\n".join(links)

    # ------------------------------------------------------------------ html
    def documents(self):
        landing = self.listing("landing", (".html",))
        for rel in landing:
            top = rel.split("/")[0]
            if "/" in rel and top not in ("worlds", "long"):
                self.fail(self.p("landing", rel), 0, "landing/ holds head, frame, return and pane, worlds/ and long/")
            elif "/" not in rel and rel not in ("head.html", "frame.html", "return.html", "pane.html") and not rel.startswith("_"):
                self.fail(self.p("landing", rel), 0, "not a part the build knows (head, frame, return, pane, or a preview-only _name.html)")
        for part in ("head.html", "frame.html"):
            if not os.path.isfile(self.p("landing", part)):
                self.fail(self.p("landing", part), 0, "missing: the page is head.html then frame.html")
        if self.problems:
            return
        self.faq = faq_entries(self)
        long_parts = []
        for rel in sorted(self.listing("landing/long", (".html",)),
                          key=lambda r: (LONG_ORDER.index(r[:-5]) if r[:-5] in LONG_ORDER else len(LONG_ORDER), r)):
            if "/" in rel:
                continue
            path = self.p("landing/long", rel)
            text = self.read("landing/long", rel)
            self.check_common(path, scan_html(text), 0, truth=True, faq=(rel == "faq.html"))
            long_parts.append(("landing/long/" + rel, text))
        ret = None
        if os.path.isfile(self.p("landing", "return.html")):
            ret = ("landing/return.html", self.read("landing", "return.html"))
            self.check_common(self.p("landing", "return.html"), scan_html(ret[1]), 0, truth=True, faq=False)
        head = ("landing/head.html", self.read("landing", "head.html"))
        frame = ("landing/frame.html", self.read("landing", "frame.html"))
        for rel, text in (head, frame):
            self.check_common(self.p(*rel.split("/")), scan_html(text), 0, truth=True, faq=False)
        doc = "index.html"
        exhibits = 0
        worlds_html = []
        for w in self.worlds:
            text, n = self.marks(doc, "landing/worlds/" + w["rel"], section_attrs(w), w["line0"] - 1)
            exhibits += n.get("EXHIBIT", 0)
            worlds_html.append(text.strip("\n"))
        if "night" in self.ids and exhibits != 1:
            self.fail(self.p("landing", "worlds"), 0, "{{EXHIBIT}} stands %d times in the worlds; night.exhibit holds it once" % exhibits)
        ret_html = self.marks(doc, ret[0], ret[1])[0].strip("\n") if ret else ""
        long_html = []
        for rel, text in long_parts:
            if rel != "landing/long/colophon.html":
                long_html.append((rel, self.marks(doc, rel, text)[0].strip("\n")))
        # the truth ledger is read off everything a visitor can meet, with the
        # generated fragments in place, so it lists them too
        ledger_rows = ledger(self, ret_html, worlds_html, [h for _, h in long_html])
        for rel, text in long_parts:
            if rel == "landing/long/colophon.html":
                if text.count("{{TRUTH_LEDGER}}") != 1:
                    self.fail(self.p(*rel.split("/")), 0, "the colophon holds {{TRUTH_LEDGER}} once")
                self.ledger_html = ledger_html(ledger_rows)
                long_html.append((rel, self.marks(doc, rel, text)[0].strip("\n")))
        long_html.sort(key=lambda p: [r for r, _ in long_parts].index(p[0]))
        page_parts = {
            "RETURN": ret_html,
            "WORLDS": "\n\n".join(worlds_html),
            "LONG": "\n\n".join(h for _, h in long_html),
        }
        head_html = self.marks(doc, head[0], head[1])[0]
        frame_html = self.marks(doc, frame[0], frame[1], assembly=page_parts)[0]
        page = head_html.rstrip("\n") + "\n" + frame_html.lstrip("\n")
        if not re.match(r"\A<!doctype html>", page, re.I):
            self.fail(self.p("landing", "head.html"), 1, "the page opens with <!doctype html>")
        self.emit(doc, page)
        if os.path.isfile(self.p("landing", "pane.html")):
            text = self.read("landing", "pane.html")
            self.check_common(self.p("landing", "pane.html"), scan_html(text), 0, truth=True, faq=False)
            if not re.search(r'<meta\s+name="robots"\s+content="[^"]*noindex', text):
                self.fail(self.p("landing", "pane.html"), 0, 'pane.html carries <meta name="robots" content="noindex">')
            self.emit("static/w/pane.html", self.marks("static/w/pane.html", "landing/pane.html", text)[0])
        if self.preview:
            for rel in landing:
                if "/" not in rel and rel.startswith("_"):
                    text = self.read("landing", rel)
                    self.emit(rel, self.marks(rel, "landing/" + rel, text)[0], preview=True)
        for site_path, parts, preview in self.pending:
            text = self.read(*parts)
            self.emit(site_path, self.marks(site_path, "/".join(parts), text)[0], preview)

    def marks(self, doc, rel, text, off=0, assembly=None):
        """resolve every {{MARK}} in one source file, for the document at doc"""
        path = self.p(*rel.split("/"))
        counts = {}

        def one(m):
            key, arg = m.group(1), m.group(2)
            line = line_of(text, m.start()) + off
            counts[key] = counts.get(key, 0) + 1
            if assembly is not None and key in assembly and arg is None:
                return assembly[key]
            if key == "asset" and arg:
                u = self.url(doc, arg)
                if u is None:
                    self.fail(path, line, "no asset w/%s" % arg)
                    return m.group(0)
                return u
            if arg is None:
                if key == "IMPORTMAP":
                    return self.import_map(doc)
                if key == "PRELOAD":
                    return self.preload(doc)
                if key == "BOOT":
                    return self.boot
                if key == "FAQ_JSONLD":
                    return faq_jsonld(self.faq, indent_of(text, m.start()))
                if key == "TRUTH_LEDGER" and rel == "landing/long/colophon.html":
                    return self.ledger_html
                if key in self.exhibit:
                    return self.exhibit[key]
                if key == "CORPUS_COUNT":
                    return str(len(self.corpus))
            if key in ("RETURN", "WORLDS", "LONG"):
                self.fail(path, line, "{{%s}} belongs in landing/frame.html" % key)
            else:
                self.fail(path, line, "unknown mark {{%s%s}}" % (key, ":" + arg if arg else ""))
            return m.group(0)

        out = MARK.sub(one, text)
        if assembly is not None:
            for key in ("WORLDS",):
                if counts.get(key) != 1:
                    self.fail(path, 0, "frame.html holds {{%s}} once" % key)
            if assembly["RETURN"] and counts.get("RETURN") != 1:
                self.fail(path, 0, "landing/return.html exists, so frame.html holds {{RETURN}} once")
            if assembly["LONG"] and counts.get("LONG") != 1:
                self.fail(path, 0, "landing/long/ has parts, so frame.html holds {{LONG}} once")
        return out, counts


# ---------------------------------------------------------------------- html scan
class Tag:
    __slots__ = ("tag", "attrs", "names", "classes", "line", "parents")

    def __init__(self, tag, attrs, line, parents):
        self.tag = tag
        self.attrs = {}
        for k, v in attrs:
            self.attrs.setdefault(k, "" if v is None else v)
        self.names = [k for k, _ in attrs]
        self.classes = set((self.attrs.get("class") or "").split())
        self.line = line
        self.parents = parents

    def get(self, k):
        return self.attrs.get(k)


class Scanner(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.tags = []
        self.stack = []

    def handle_starttag(self, tag, attrs):
        t = Tag(tag, attrs, self.getpos()[0], list(self.stack))
        self.tags.append(t)
        if tag not in VOID:
            self.stack.append(t)

    def handle_startendtag(self, tag, attrs):
        self.tags.append(Tag(tag, attrs, self.getpos()[0], list(self.stack)))

    def handle_endtag(self, tag):
        for i in range(len(self.stack) - 1, -1, -1):
            if self.stack[i].tag == tag:
                del self.stack[i:]
                break


def scan_html(text):
    s = Scanner()
    s.feed(text)
    s.close()
    return s.tags


def section_attrs(w):
    """the world's text with data-title, data-enter and data-client from its
    frontmatter written onto its <section data-world> start tag, last"""
    text = w["text"]
    add = "".join(' data-%s="%s"' % (k, esc(w["fm"][k])) for k in SECTION_FM if w["fm"].get(k))
    for m in START_TAG.finditer(text):
        if not re.search(r"\sdata-world\s*=", m.group(0)):
            continue
        end = m.end() - (2 if m.group(0).endswith("/>") else 1)
        return text[:end].rstrip(" ") + add + text[end:]
    return text     # no section: check_world has already said so


def line_of(text, pos):
    return text.count("\n", 0, pos) + 1


def indent_of(text, pos):
    """the leading whitespace of the line pos stands on"""
    start = text.rfind("\n", 0, pos) + 1
    return len(text[start:pos]) - len(text[start:pos].lstrip(" "))


# ---------------------------------------------------------------------- the ledger
def ledger(b, ret_html, worlds_html, long_html):
    rows = []
    parts = [("Return card", ret_html)] if ret_html else []
    parts += [(w["title"], h) for w, h in zip(b.worlds, worlds_html)]
    parts += [("Long version", h) for h in long_html]
    for where, text in parts:
        for t in scan_html(text):
            tag = t.get("data-truth")
            if tag not in TRUTH:
                continue
            rows.append((where, label(t, where), tag))
    return rows


def label(t, where):
    for k in ("data-label", "data-beat", "id", "aria-label"):
        if t.get(k):
            return t.get(k)
    beat = next((p.get("data-beat") for p in reversed(t.parents) if p.get("data-beat")), None)
    what = "pane" if "pane" in t.classes else t.tag
    return "%s in %s" % (what, beat or where)


def ledger_html(rows):
    out = ['<table class="ledger">',
           "<thead><tr><th>Where</th><th>What</th><th>What it is</th></tr></thead>",
           "<tbody>"]
    for where, what, tag in rows:
        out.append('<tr data-truth="%s"><td>%s</td><td>%s</td><td>%s</td></tr>'
                   % (tag, esc(where), esc(what), esc(TRUTH[tag])))
    out.append("</tbody>")
    out.append("</table>")
    return "\n".join(out)


# ---------------------------------------------------------------------- the corpus
def split_doc(text):
    if not text.startswith("---\n"):
        return [], text
    end = text.index("\n---\n", 4)
    return text[4:end].split("\n"), text[end + 5:]


def fm_get(lines, key):
    for line in lines:
        if line.startswith(key + ":"):
            v = line[len(key) + 1:].strip()
            if len(v) >= 2 and v[0] == '"' and v[-1] == '"':
                v = v[1:-1].replace('\\"', '"').replace("\\\\", "\\")
            return v
    return ""


def load_corpus(b):
    out = []
    top = os.path.join(CORPUS, "memory")
    if not os.path.isdir(top):
        b.fail(top, 0, "the example corpus is missing")
        return out
    for scope in sorted(os.listdir(top)):
        if scope.startswith("."):
            continue
        for name in sorted(os.listdir(os.path.join(top, scope))):
            if not name.endswith(".md"):
                continue
            path = os.path.join(top, scope, name)
            with open(path, encoding="utf-8") as f:
                text = f.read()
            fm, body = split_doc(text)
            m = {"path": "memory/%s/%s" % (scope, name), "project": "" if scope == "_global" else scope,
                 "name": fm_get(fm, "name"), "kind": fm_get(fm, "kind"), "description": fm_get(fm, "description"),
                 "created": fm_get(fm, "created"), "text": text, "fm": fm, "body": body, "file": path}
            if m["kind"] not in KINDS:
                b.fail(path, 0, "kind %r has no band in the sky (%s)" % (m["kind"], ", ".join(KINDS)))
            if not re.match(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$", m["created"]):
                b.fail(path, 0, "created %r is not an RFC 3339 UTC time" % m["created"])
            out.append(m)
    out.sort(key=lambda m: (m["created"], m["path"]))
    return out


def fnv1a(s):
    """32-bit FNV-1a over the UTF-8 bytes: the same function sky.js and audio.js
    apply to a visitor's own memory names"""
    h = 0x811C9DC5
    for byte in s.encode("utf-8"):
        h = ((h ^ byte) * 0x01000193) & 0xFFFFFFFF
    return h


def when(iso):
    return datetime.strptime(iso, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)


def sky(b, corpus):
    if not corpus:
        return {"span": None, "kinds": KINDS, "stars": []}
    t0, t1 = when(corpus[0]["created"]), when(corpus[-1]["created"])
    span = (t1 - t0).total_seconds() or 1.0
    stars = []
    for m in corpus:
        if m["kind"] not in KINDS:
            continue
        stars.append({"name": m["name"], "kind": m["kind"], "project": m["project"], "created": m["created"],
                      "path": m["path"], "x": round((when(m["created"]) - t0).total_seconds() / span, 6),
                      "band": KINDS.index(m["kind"]), "hash": fnv1a(m["name"])})
    return {"span": {"from": corpus[0]["created"], "to": corpus[-1]["created"]}, "kinds": KINDS, "stars": stars}


def exhibit(b, corpus):
    mem = next((m for m in corpus if m["name"] == EXHIBIT_MEMORY), None)
    bpath = os.path.join(CORPUS, "briefing.txt")
    if mem is None:
        b.fail(CORPUS, 0, "night.exhibit's memory %s is not in the corpus" % EXHIBIT_MEMORY)
        return {}
    try:
        with open(bpath, encoding="utf-8") as f:
            brief = f.read().rstrip("\n")
    except OSError:
        b.fail(bpath, 0, "the corpus has no briefing")
        return {}
    blocks = brief.split("\n\n")
    ci = next((i for i, blk in enumerate(blocks) if blk.startswith("Constraints (")), None)
    first = blocks[ci].split("\n")[1] if ci is not None and "\n" in blocks[ci] else ""
    if not first.startswith("- %s: " % EXHIBIT_MEMORY):
        b.fail(bpath, 0, "the briefing's first constraint line is not %s" % EXHIBIT_MEMORY)
        return {}
    if EXHIBIT_BRIEFED not in brief:
        b.fail(bpath, 0, "the briefing does not carry the date the build gives it (%s)" % EXHIBIT_BRIEFED)
    written = mem["created"][:10]
    days = (datetime.strptime(EXHIBIT_BRIEFED, "%Y-%m-%d") - datetime.strptime(written, "%Y-%m-%d")).days
    excerpt = blocks[0] + "\n\n" + blocks[ci]
    lines = []
    for line in esc(excerpt).split("\n"):
        if line == esc(first):
            line = '<mark class="exhibit-hit">%s</mark>' % line
        lines.append(cut(line))
    lines.append('<span class="cut" title="the rest of this briefing is on /example/">%s</span>' % esc(CUT))
    frag = "\n".join([
        '<figure class="exhibit" data-truth="real-file" data-label="night.exhibit: a memory and the briefing that carried it"'
        ' data-written="%s" data-briefed="%s" data-days="%d">' % (written, EXHIBIT_BRIEFED, days),
        '<div class="exhibit-part exhibit-memory">',
        '<p class="exhibit-file"><span>~/.seamless/</span>%s</p>' % esc(mem["path"]),
        '<pre class="exhibit-text">%s</pre>' % cut(esc(mem["text"].rstrip("\n"))),
        "</div>",
        '<div class="exhibit-part exhibit-briefing">',
        '<p class="exhibit-file">SessionStart hook, %s</p>' % esc(long_date(EXHIBIT_BRIEFED, year=True)),
        '<pre class="exhibit-text">%s</pre>' % "\n".join(lines),
        "</div>",
        "</figure>",
    ])
    return {"EXHIBIT": frag, "EXHIBIT_WRITTEN": long_date(written), "EXHIBIT_BRIEFED": long_date(EXHIBIT_BRIEFED),
            "EXHIBIT_DAYS": str(days)}


def long_date(day, year=False):
    y, mo, d = day.split("-")
    s = "%d %s" % (int(d), MONTHS[int(mo) - 1])
    return s + " " + y if year else s


def cut(escaped):
    return escaped.replace(esc(CUT), '<span class="cut" title="cut from this copy">%s</span>' % esc(CUT))


# ---------------------------------------------------------------------- since.json
def since(b):
    try:
        with open(CHANGELOG, encoding="utf-8") as f:
            text = f.read()
    except OSError:
        b.fail(CHANGELOG, 0, "missing")
        return []
    out, cur, section = [], None, None
    for n, line in enumerate(text.split("\n"), 1):
        m = re.match(r"^## (v\d+\.\d+\.\d+(?:-[0-9A-Za-z.]+)?) \{#([a-z0-9-]+)\}\s*$", line)
        if m:
            cur = {"version": m.group(1), "anchor": m.group(2), "date": "", "line": "", "first": "", "n": n}
            out.append(cur)
            section = None
            continue
        if cur is None:
            continue
        m = re.match(r"^Released (\d{4}-\d\d-\d\d)\b", line)
        if m and not cur["date"]:
            cur["date"] = m.group(1)
        elif line.startswith("### "):
            section = line[4:].strip()
        elif line.startswith("- "):
            subject = plain_subject(line[2:])
            if section == "Features" and not cur["line"]:
                cur["line"] = subject
            if not cur["first"]:
                cur["first"] = subject
    for r in out:
        if not r["date"]:
            b.fail(CHANGELOG, r["n"], "%s has no Released line" % r["version"])
        r["line"] = r["line"] or r["first"]
        del r["first"], r["n"]
    return out


def plain_subject(s):
    s = re.sub(r"^[a-z]+(?:\([^)]*\))?!?:\s*", "", s.strip())
    s = html.unescape(s).replace("`", "")
    return s


# ---------------------------------------------------------------------- board.json
def board(b):
    path = b.p("data", "board.txt")
    if not os.path.isfile(path):
        b.fail(path, 0, "missing: the fleet world's six step titles")
        return []
    steps = []
    with open(path, encoding="utf-8") as f:
        lines = f.read().split("\n")
    for n, line in enumerate(lines, 1):
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        cols = [c.strip() for c in line.split("|")]
        if len(cols) != 4:
            b.fail(path, n, "a step is: <number> | <task id> | <title> | <numbers it waits on>")
            continue
        num, task, title, after = cols
        want = str(len(steps) + 1)
        if num != want:
            b.fail(path, n, "step %r out of order (expected %s)" % (num, want))
        if not re.match(r"^01[0-9A-HJKMNP-TV-Z]{24}$", task):
            b.fail(path, n, "%r is not a task id" % task)
        if not title or title.startswith("["):
            b.fail(path, n, "a title is copied without its model tag")
        deps = [d.strip() for d in after.split(",") if d.strip()]
        for d in deps:
            if not d.isdigit() or not 1 <= int(d) < int(want):
                b.fail(path, n, "step %s waits on %r, which is not an earlier step" % (want, d))
        steps.append({"id": want, "title": title, "after": deps})
    if len(steps) != 6:
        b.fail(path, 0, "the board has six steps, not %d" % len(steps))
    return steps


# ---------------------------------------------------------------------- the FAQ
class FaqScan(HTMLParser):
    """the FAQ as site-check reads it: a <details> whose <summary> is bare is a
    question; the rest of the <details> is its answer, as text, with each link's
    address after its words"""

    BLOCK = {"p", "div", "li", "ul", "ol", "br", "pre", "table", "tr", "td", "th", "dl", "dt", "dd", "blockquote"}

    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.entries = []
        self.cur = None
        self.where = None
        self.links = []
        self.stem = ""
        self.stem_buf = None

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "details" and self.cur is None:
            self.cur = {"q": [], "a": [], "line": self.getpos()[0], "bare": False, "stem": self.stem}
            self.where = None
        elif tag == "summary" and self.cur is not None:
            self.cur["bare"] = not attrs
            self.where = "q"
        elif self.cur is not None and self.where == "a":
            if tag in self.BLOCK:
                self.cur["a"].append(" ")
            if tag == "a":
                self.links.append(a.get("href") or "")
        elif tag == "p" and "faq-stem" in (a.get("class") or "").split():
            self.stem_buf = []

    def handle_endtag(self, tag):
        if self.cur is not None:
            if tag == "summary" and self.where == "q":
                self.where = "a"
            elif tag == "details":
                self.entries.append(self.cur)
                self.cur, self.where = None, None
            elif self.where == "a":
                if tag == "a" and self.links:
                    href = self.links.pop()
                    if href and not href.startswith("#"):    # an anchor on the page means nothing off it
                        self.cur["a"].append(" (%s)" % urljoin(SITE_URL, href))
                if tag in self.BLOCK:
                    self.cur["a"].append(" ")
        elif tag == "p" and self.stem_buf is not None:
            self.stem = re.sub(r"\s+", " ", "".join(self.stem_buf)).strip()
            self.stem_buf = None

    def handle_data(self, data):
        if self.cur is not None and self.where in ("q", "a"):
            self.cur[self.where].append(data)
        elif self.stem_buf is not None:
            self.stem_buf.append(data)


def faq_entries(b):
    path = b.p("landing", "long", "faq.html")
    if not os.path.isfile(path):
        return []
    with open(path, encoding="utf-8") as f:
        text = f.read()
    s = FaqScan()
    s.feed(text)
    s.close()
    out = []
    for e in s.entries:
        if not e["bare"]:
            continue
        q = re.sub(r"\s+", " ", "".join(e["q"])).strip()
        if q.startswith("…") and e["stem"]:
            q = e["stem"].rstrip("…").rstrip() + " " + q[1:].lstrip()
        a = re.sub(r"\s+", " ", "".join(e["a"])).strip()
        a = re.sub(r" ([.,;:!?)])", r"\1", a)
        for what, val in (("question", q), ("answer", a)):
            if not val:
                b.fail(path, e["line"], "an FAQ entry has no %s" % what)
            if '"' in val:
                b.fail(path, e["line"], "the %s holds a double quote, which site-check cannot read in JSON-LD; rephrase" % what)
            if "</" in val:
                b.fail(path, e["line"], "the %s holds </, which would end the JSON-LD script" % what)
        out.append({"@type": "Question", "name": q, "acceptedAnswer": {"@type": "Answer", "text": a}})
    return out


def faq_jsonld(entries, column):
    text = json.dumps(entries, indent=2, ensure_ascii=False)
    return text.replace("\n", "\n" + " " * column)


# ---------------------------------------------------------------------- output
def esc(s):
    return html.escape(s, quote=True)


def dump(obj):
    return json.dumps(obj, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n"


def preview_only(rel):
    return any(part.startswith("_") for part in rel.split("/"))


def display(path):
    path = os.path.abspath(path)
    if path == ROOT or path.startswith(ROOT + os.sep):
        return os.path.relpath(path, ROOT)
    return path


def build(src, preview):
    return Build(src, preview).run()


def write_tree(out, files):
    """replace out with files; refuse a folder that is not an earlier build"""
    if os.path.exists(out):
        if not os.path.isdir(out):
            raise Problems(["%s is not a folder" % display(out)])
        if os.listdir(out) and not os.path.isfile(os.path.join(out, MARKER)):
            raise Problems(["%s holds files no build wrote (no %s); choose an empty folder" % (display(out), MARKER)])
        shutil.rmtree(out)
    for rel in sorted(files):
        path = os.path.join(out, *rel.split("/"))
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "wb") as f:
            f.write(files[rel])
    with open(os.path.join(out, MARKER), "w", encoding="utf-8") as f:
        f.write("written by site-src/build.py; the next build replaces this whole folder\n")


def published(src):
    return build(src, preview=False)


def check(src, docs):
    files = published(src)
    if not os.path.isdir(os.path.join(docs, "static", "w")):
        print("site-build: the build is valid; %s does not exist yet, so there is nothing to compare "
              "(the cutover step writes it)" % display(os.path.join(docs, "static", "w")))
        return 0
    stale = []
    for rel in sorted(files):
        path = os.path.join(docs, *rel.split("/"))
        have = None
        if os.path.isfile(path):
            with open(path, "rb") as f:
                have = f.read()
        if have != files[rel]:
            stale.append(rel)
    wdir = os.path.join(docs, "static", "w")
    for root, _, names in os.walk(wdir):
        for name in names:
            rel = posixpath.join(*os.path.relpath(os.path.join(root, name), docs).split(os.sep))
            if rel not in files:
                stale.append(rel + " (no source makes it)")
    if stale:
        print("site-build: docs/ is stale; run python3 site-src/build.py --publish and commit:\n  "
              + "\n  ".join(sorted(stale)), file=sys.stderr)
        return 1
    print("site-build: docs/ matches site-src/ (%d files)" % len(files))
    return 0


def publish(src, docs):
    files = published(src)
    wdir = os.path.join(docs, "static", "w")
    if os.path.isdir(wdir):
        shutil.rmtree(wdir)
    for rel in sorted(files):
        path = os.path.join(docs, *rel.split("/"))
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "wb") as f:
            f.write(files[rel])
    print("site-build: published %d files into %s" % (len(files), display(docs)))
    return 0


USAGE = """usage: build.py (--out DIR | --check | --publish) [--src DIR] [--docs DIR]
  --out DIR   write a complete preview tree to DIR (make site-build)
  --check     build the published set in memory and compare it with docs/
  --publish   write the published set into docs/ (the cutover step, and every change after it)
  --src DIR   the source tree (default: this script's folder)
  --docs DIR  the published site (default: the repository's docs/)"""


def main(argv):
    args, opts = list(argv), {}
    while args:
        a = args.pop(0)
        if a in ("--out", "--src", "--docs") and args:
            opts[a] = args.pop(0)
        elif a in ("--check", "--publish"):
            opts[a] = True
        else:
            print(USAGE, file=sys.stderr)
            return 2
    modes = [m for m in ("--out", "--check", "--publish") if m in opts]
    if len(modes) != 1:
        print(USAGE, file=sys.stderr)
        return 2
    src = os.path.abspath(opts.get("--src", HERE))
    docs = os.path.abspath(opts.get("--docs", os.path.join(ROOT, "docs")))
    try:
        if "--check" in opts:
            return check(src, docs)
        if "--publish" in opts:
            return publish(src, docs)
        out = os.path.abspath(opts["--out"])
        real_docs = os.path.join(ROOT, "docs")
        if out == real_docs or out.startswith(real_docs + os.sep):
            print("site-build: a preview tree never goes under docs/; use --publish", file=sys.stderr)
            return 2
        files = build(src, preview=True)
        write_tree(out, files)
        index = len(files.get("index.html", b""))
        print("site-build: wrote %d files to %s (index.html %d bytes)" % (len(files), display(out), index))
        return 0
    except Problems as e:
        for line in e.args[0]:
            print(line, file=sys.stderr)
        print("site-build: %d problem%s" % (len(e.args[0]), "" if len(e.args[0]) == 1 else "s"), file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
