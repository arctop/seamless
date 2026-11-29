// site-src/build.py: its validators, its generators and its outputs. Every
// test builds a throwaway copy of the tree, so nothing here writes into the
// repository.
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { after, describe, test } from "node:test";
import {
  ROOT, build, cleanup, edit, fixture, fnv1a, importMap, jsonld, lineOf, ok, refused, sha8, tree, write,
} from "./helpers.mjs";

after(cleanup);

const W = (f, name) => path.join(f.src, "landing", "worlds", name);
const read = (f, rel) => fs.readFileSync(path.join(f.out, rel), "utf8");
const data = (f, name) => JSON.parse(read(f, `static/w/data/${name}`));

describe("the placeholder tree", () => {
  test("builds, and builds byte-identically twice", () => {
    const f = fixture();
    ok(f);
    const first = tree(f.out);
    ok(f);
    const second = tree(f.out);
    assert.deepEqual(Object.keys(second).sort(), Object.keys(first).sort());
    for (const k of Object.keys(first)) assert.ok(first[k].equals(second[k]), `${k} differs between two builds`);
    assert.ok(first["index.html"], "no index.html");
    assert.ok(first["static/w/pane.html"], "no pane.html");
  });

  test("the worlds stand in order, each with its anchor", () => {
    const f = fixture();
    ok(f);
    const html = read(f, "index.html");
    const ids = [...html.matchAll(/<section data-world="([a-z-]+)" id="([a-z-]+)"/g)].map((m) => [m[1], m[2]]);
    const want = ["monday", "tuesday", "wednesday", "night", "fleet", "border", "atlas", "observatory", "home"];
    assert.deepEqual(ids.map((x) => x[0]), want);
    for (const [w, id] of ids) assert.equal(w, id);
    assert.doesNotMatch(html, /\{\{/, "a mark was left unfilled");
    assert.doesNotMatch(html, /^id: monday$/m, "the frontmatter comment reached the page");
  });

  test("every ?v= is the content hash of the file it names", () => {
    const f = fixture();
    ok(f);
    for (const doc of ["index.html", "static/w/pane.html"]) {
      const html = read(f, doc);
      const refs = [...html.matchAll(/"(?:\.\/)?([^"?]+)\?v=([0-9a-f]{8})"/g)];
      assert.ok(refs.length > 5, `${doc} stamps too few assets`);
      for (const [, rel, h] of refs) {
        const file = path.join(f.out, path.dirname(doc), rel);
        assert.equal(sha8(fs.readFileSync(file)), h, `${doc}: ${rel}`);
      }
    }
  });
});

describe("validating world partials", () => {
  test("a beat without a truth tag fails with its file and line", () => {
    const f = fixture();
    const file = W(f, "00-monday.html");
    const line = lineOf(file, 'data-beat="monday.tell"');
    edit(file, 'data-beat="monday.tell" data-truth="illustration"', 'data-beat="monday.tell"');
    const err = refused(f);
    assert.match(err, new RegExp(`landing/worlds/00-monday\\.html:${line}: beat monday\\.tell has no data-truth`));
  });

  test("a pane or a figure without a truth tag fails, and so does an unknown tag", () => {
    const f = fixture();
    edit(W(f, "01-tuesday.html"), '<div class="pane" data-truth="illustration">', '<div class="pane">');
    edit(W(f, "04-fleet.html"), "<h2>The fleet</h2>", '<h2>The fleet</h2>\n  <figure><img alt="" src="x.webp"></figure>');
    edit(W(f, "05-border.html"), 'data-truth="illustration" data-say', 'data-truth="made-up" data-say');
    const err = refused(f);
    assert.match(err, /01-tuesday\.html:\d+: <div class="pane"> has no data-truth/);
    assert.match(err, /04-fleet\.html:\d+: <figure> has no data-truth/);
    assert.match(err, /05-border\.html:\d+: data-truth='made-up' is not one of/);
  });

  test("beat ids are unique, prefixed by the world or a session it declares, and say something", () => {
    const f = fixture();
    const monday = W(f, "00-monday.html");
    edit(monday, "  </div>\n</section>",
      '    <p data-beat="monday.tell" data-truth="illustration" data-say="again">x</p>\n' +
      '    <p data-beat="sunday.rest" data-truth="illustration" data-say="x">x</p>\n' +
      '    <p data-beat="monday.quiet" data-truth="illustration">x</p>\n' +
      '    <p data-beat="Monday" data-truth="illustration" data-say="x">x</p>\n' +
      "  </div>\n</section>");
    const err = refused(f);
    assert.match(err, /00-monday\.html:\d+: beat monday\.tell is also at .*00-monday\.html:\d+/);
    assert.match(err, /beat sunday\.rest: its prefix is neither the world's id \(monday\) nor a data-session/);
    assert.match(err, /beat monday\.quiet has no data-say sentence/);
    assert.match(err, /beat id 'Monday' is <prefix>\.<name>/);
  });

  test("a second session's beats pass, and its name may not be a world's", () => {
    const f = fixture();
    ok(f);
    assert.match(read(f, "index.html"), /data-beat="thursday\.briefed"/);
    edit(W(f, "02-wednesday.html"), 'data-session="thursday"', 'data-session="tuesday"');
    edit(W(f, "02-wednesday.html"), 'data-beat="thursday.briefed"', 'data-beat="tuesday.briefed"');
    assert.match(refused(f), /data-session 'tuesday' is a world's id/);
  });

  test("the frontmatter is checked against the file name", () => {
    const f = fixture();
    edit(W(f, "00-monday.html"), "order: 0", "order: 4");
    edit(W(f, "01-tuesday.html"), "id: tuesday", "id: tues");
    edit(W(f, "02-wednesday.html"), "enter: seam", "enter: seam\ncolor: rose");
    edit(W(f, "03-night.html"), "enter: seamless", "enter: maybe");
    const err = refused(f);
    assert.match(err, /00-monday\.html:2: frontmatter order '4' does not match the file name's 00/);
    assert.match(err, /01-tuesday\.html:2: frontmatter id 'tues' does not match the file name's 'tuesday'/);
    assert.match(err, /02-wednesday\.html:6: unknown frontmatter key 'color'/);
    assert.match(err, /03-night\.html:\d+: enter is seam or seamless/);
  });

  test("the world's section carries its id as the anchor", () => {
    const f = fixture();
    edit(W(f, "06-atlas.html"), 'id="atlas"', 'id="sky"');
    assert.match(refused(f), /06-atlas\.html:\d+: the world's section carries id='atlas'/);
  });

  test("the section carries its frontmatter's title, enter and client, which no partial writes itself", () => {
    const f = fixture();
    ok(f);
    const html = read(f, "index.html");
    assert.match(html, /<section data-world="monday" id="monday" class="world" data-title="Monday" data-enter="seam" data-client="Claude Code">/);
    assert.match(html, /<section data-world="fleet" id="fleet" class="world" data-title="The fleet" data-enter="seamless">/);
    assert.match(html, /<section data-world="night" [^>]*data-title="The night between"/);
    edit(W(f, "01-tuesday.html"), 'class="world">', 'class="world" data-client="Codex">');
    assert.match(refused(f), /01-tuesday\.html:\d+: data-client on the world's section comes from the frontmatter's client/);
  });

  test("data-copy is the last attribute, and a bare summary is FAQ-only", () => {
    const f = fixture();
    edit(W(f, "08-home.html"), "<h2>Home</h2>",
      '<h2>Home</h2>\n  <span class="cmd" data-copy="seamlessd setup" title="copy">seamlessd setup</span>\n' +
      "  <details><summary>More</summary><p>x</p></details>");
    const err = refused(f);
    assert.match(err, /08-home\.html:\d+: data-copy must be the last attribute/);
    assert.match(err, /08-home\.html:\d+: a bare <summary> outside the FAQ/);
    // the FAQ itself is the one place a bare summary belongs
    assert.doesNotMatch(err, /faq\.html/);
  });

  test("an asset with no world fails", () => {
    const f = fixture();
    write(path.join(f.src, "css", "worlds", "sunday.css"), '[data-world="sunday"] {}\n');
    write(path.join(f.src, "js", "worlds", "sunday.js"), "export default {};\n");
    write(path.join(f.src, "glsl", "worlds", "sunday.glsl"), "// x\n");
    const err = refused(f);
    assert.match(err, /css\/worlds\/sunday\.css: no world has this id/);
    assert.match(err, /js\/worlds\/sunday\.js: no world has this id/);
    assert.match(err, /glsl\/worlds\/sunday\.glsl: no world has this id/);
  });

  test("an unknown mark, or a frame mark outside the frame, fails with file and line", () => {
    const f = fixture();
    const file = W(f, "07-observatory.html");
    edit(file, "<h2>The observatory</h2>", "<h2>The observatory</h2>\n  <p>{{STARS}} {{WORLDS}} {{asset:nope.css}}</p>");
    const line = lineOf(file, "{{STARS}}");
    const err = refused(f);
    assert.match(err, new RegExp(`07-observatory\\.html:${line}: unknown mark \\{\\{STARS\\}\\}`));
    assert.match(err, /\{\{WORLDS\}\} belongs in landing\/frame\.html/);
    assert.match(err, /no asset w\/nope\.css/);
  });
});

describe("the generated data", () => {
  test("corpus.json holds the 24 corpus files verbatim, July to November", () => {
    const f = fixture();
    ok(f);
    const { files } = data(f, "corpus.json");
    assert.equal(files.length, 24);
    assert.equal(files[0].created.slice(0, 10), "2026-07-16");
    assert.ok(files.at(-1).created.startsWith("2026-11"));
    for (const m of files) {
      const disk = fs.readFileSync(path.join(ROOT, "scripts", "example", "corpus", m.path), "utf8");
      assert.equal(m.text, disk, m.path);
      assert.ok(m.name && m.kind && m.description, m.path);
    }
  });

  test("sky.json places every star by date and kind, with a hash JavaScript can repeat", () => {
    const f = fixture();
    ok(f);
    const s = data(f, "sky.json");
    assert.equal(s.stars.length, 24);
    assert.equal(s.span.from.slice(0, 10), "2026-07-16");
    assert.equal(s.stars[0].x, 0);
    assert.equal(s.stars.at(-1).x, 1);
    for (let i = 1; i < s.stars.length; i++) assert.ok(s.stars[i].x >= s.stars[i - 1].x, "x follows created");
    for (const star of s.stars) {
      assert.equal(s.kinds[star.band], star.kind);
      assert.equal(star.hash, fnv1a(star.name), star.name);
    }
  });

  test("since.json lists every release newest first, with a date and a plain line", () => {
    const f = fixture();
    ok(f);
    const { releases } = data(f, "since.json");
    const md = fs.readFileSync(path.join(ROOT, "docs-src", "changelog.md"), "utf8");
    const heads = [...md.matchAll(/^## (v\S+) \{#/gm)].map((m) => m[1]);
    assert.deepEqual(releases.map((r) => r.version), heads);
    for (const r of releases) {
      assert.match(r.date, /^\d{4}-\d\d-\d\d$/, r.version);
      assert.doesNotMatch(r.line, /^[a-z]+(\([^)]*\))?:/, `${r.version} keeps its commit prefix`);
      assert.doesNotMatch(r.line, /&[a-z]+;|`/, `${r.version} keeps markup`);
    }
  });

  test("board.json is six real step titles without model tags, each waiting on earlier ones", () => {
    const f = fixture();
    ok(f);
    const { steps } = data(f, "board.json");
    assert.deepEqual(steps.map((s) => s.id), ["1", "2", "3", "4", "5", "6"]);
    for (const s of steps) {
      assert.doesNotMatch(s.title, /^\[/);
      for (const d of s.after) assert.ok(Number(d) < Number(s.id));
    }
    const board = path.join(f.src, "data", "board.txt");
    edit(board, "| Frozen contracts", "| [opus] Frozen contracts");
    edit(board, "| 3, 4", "| 3, 9");
    const err = refused(f);
    assert.match(err, /board\.txt:\d+: a title is copied without its model tag/);
    assert.match(err, /board\.txt:\d+: step 5 waits on '9'/);
  });

  test("the exhibit is generated from the corpus with its cuts, once", () => {
    const f = fixture();
    ok(f);
    const html = read(f, "index.html");
    const fig = html.slice(html.indexOf('<figure class="exhibit"'), html.indexOf("</figure>"));
    assert.match(fig, /data-truth="real-file"/);
    assert.match(fig, /data-written="2026-08-18" data-briefed="2026-11-20" data-days="94"/);
    assert.match(fig, /memory\/_global\/zsh-equals-expansion-breaks-bare-double-equals\.md/);
    assert.match(fig, /<mark class="exhibit-hit">- zsh-equals-expansion-breaks-bare-double-equals: /);
    assert.match(fig, /Constraints \(binding for every session\):/);
    assert.ok((fig.match(/class="cut"/g) || []).length >= 3, "the corpus's cuts and the excerpt's end are marked");
    assert.match(html, /written on 18 August, first line of a briefing on 20 November, 94 days later/);
    edit(W(f, "03-night.html"), "    {{EXHIBIT}}\n", "");
    assert.match(refused(f), /\{\{EXHIBIT\}\} stands 0 times in the worlds/);
  });

  test("the FAQ's JSON-LD is generated from the FAQ, as the hand-written landing writes it", () => {
    // The landing at docs/index.html carries a hand-written FAQ and its JSON-LD
    // twin, which site-check holds together. Fed that FAQ, the build must write
    // the same Questions.
    const page = fs.readFileSync(path.join(ROOT, "docs", "index.html"), "utf8");
    const at = page.indexOf('id="faq"');
    if (at < 0) return;
    const start = page.lastIndexOf("<section", at);
    const section = page.slice(start, page.indexOf("</section>", at) + "</section>".length);
    const f = fixture();
    write(path.join(f.src, "landing", "long", "faq.html"), section + "\n");
    ok(f);
    const want = jsonld(page)["@graph"].find((g) => g["@type"] === "FAQPage").mainEntity;
    const got = jsonld(read(f, "index.html"))["@graph"].find((g) => g["@type"] === "FAQPage").mainEntity;
    assert.ok(want.length >= 20, "the landing's FAQ is shorter than expected");
    assert.deepEqual(got, want);
  });

  test("an FAQ answer with a double quote fails, because site-check cannot read it", () => {
    const f = fixture();
    edit(path.join(f.src, "landing", "long", "faq.html"), "one task queue", 'one "task queue"');
    assert.match(refused(f), /faq\.html:\d+: the answer holds a double quote/);
  });

  test("the truth ledger lists every tagged element, the exhibit included", () => {
    const f = fixture();
    ok(f);
    const html = read(f, "index.html");
    const table = html.slice(html.indexOf('<table class="ledger">'), html.indexOf("</table>"));
    assert.match(table, /<td>Monday<\/td><td>monday\.tell<\/td><td>illustration<\/td>/);
    assert.match(table, /<td>The night between<\/td><td>night\.exhibit: a memory and the briefing that carried it<\/td><td>real file<\/td>/);
    assert.match(table, /<td>Wednesday<\/td><td>thursday\.briefed<\/td>/);
  });
});

describe("modules, extras and import maps", () => {
  test("the extras table is made from each extra's // when: and // if: lines", async () => {
    const f = fixture();
    write(path.join(f.src, "js", "extras", "windows.js"),
      "// when: hello, world:fleet, key:shift+w, event:resize\n// if: window.screenX !== undefined\nexport default () => {};\n");
    write(path.join(f.src, "js", "extras", "helper.js"), "// when: call\nexport default () => {};\n");
    ok(f);
    const table = read(f, "static/w/extras.js");
    assert.match(table, /name: "hello", when: Object\.freeze\(\["load"\]\)/);
    assert.match(table, /test: \(\) => \(window\.screenX !== undefined\), load: \(\) => import\("w\/extras\/windows"\)/);
    // the table is a module of its own: import it and read it back
    const rows = (await import("data:text/javascript," + encodeURIComponent(table))).default;
    assert.deepEqual(rows.map((r) => [r.name, [...r.when]]), [
      ["hello", ["load"]],
      ["helper", ["call"]],
      ["windows", ["hello", "world:fleet", "key:shift+w", "event:resize"]],
    ]);
    assert.equal(rows[1].test(), true);
    assert.ok(Object.isFrozen(rows) && Object.isFrozen(rows[2].when));
  });

  test("an extra without a // when: line, or with a trigger the build does not know, fails", () => {
    const f = fixture();
    write(path.join(f.src, "js", "extras", "mute.js"), "// a flourish that forgot its trigger\nexport default () => {};\n");
    write(path.join(f.src, "js", "extras", "odd.js"), "// when: load, sometimes, world:mars, key:\nexport default () => {};\n");
    const err = refused(f);
    assert.match(err, /js\/extras\/mute\.js: an extra opens with a \/\/ when: <trigger> line/);
    assert.match(err, /js\/extras\/odd\.js:1: unknown trigger 'sometimes'/);
    assert.match(err, /js\/extras\/odd\.js:1: trigger 'world:mars': no world has that id/);
    assert.match(err, /js\/extras\/odd\.js:1: trigger 'key:' needs its chord/);
  });

  test("a module may not import an extra statically, nor a module the build does not make", () => {
    const f = fixture();
    edit(path.join(f.src, "js", "core.js"), 'import extras from "w/extras";',
      'import extras from "w/extras";\nimport hello from "w/extras/hello";\nimport { x } from "w/nowhere";');
    const err = refused(f);
    assert.match(err, /js\/core\.js:\d+: imports the extra w\/extras\/hello statically/);
    assert.match(err, /js\/core\.js:\d+: imports w\/nowhere, which the build does not make/);
  });

  test("both import maps name every module and data file; only core's own imports are preloaded", () => {
    const f = fixture();
    write(path.join(f.src, "js", "model.js"), "export const model = {};\n");
    edit(path.join(f.src, "js", "core.js"), 'import extras from "w/extras";', 'import extras from "w/extras";\nimport { model } from "w/model";');
    write(path.join(f.src, "js", "worlds", "monday.js"), "export default { id: 'monday' };\n");
    ok(f);
    const index = read(f, "index.html");
    const pane = read(f, "static/w/pane.html");
    for (const [doc, html, prefix] of [["index", index, "./static/w/"], ["pane", pane, "./"]]) {
      const map = importMap(html);
      for (const key of ["w/core", "w/model", "w/extras", "w/extras/hello", "w/shaders", "w/worlds/monday", "w/data/sky.json", "w/base.css"]) {
        assert.ok(map[key], `${doc} map has no ${key}`);
        assert.ok(map[key].startsWith(prefix), `${doc}: ${key} -> ${map[key]}`);
      }
    }
    const preloads = [...index.matchAll(/<link rel="modulepreload" href="static\/w\/([^"?]+)\?v=/g)].map((m) => m[1]);
    assert.deepEqual(preloads, ["core.js", "extras.js", "model.js"]);
  });

  test("glsl is inlined into w/shaders.js, keyed by its path", () => {
    const f = fixture();
    write(path.join(f.src, "glsl", "lib.glsl"), "float lum(vec3 c) { return dot(c, vec3(0.2126, 0.7152, 0.0722)); }\n");
    write(path.join(f.src, "glsl", "worlds", "monday.glsl"), "// monday\n");
    ok(f);
    const src = read(f, "static/w/shaders.js");
    assert.match(src, /"lib\.glsl": "float lum\(vec3 c\)/);
    assert.match(src, /"worlds\/monday\.glsl": "\/\/ monday\\n"/);
  });

  test("css is bundled in its fixed order, and every other stylesheet stands alone", () => {
    const f = fixture();
    write(path.join(f.src, "css", "hud.css"), ".hud{}\n");
    write(path.join(f.src, "css", "worlds", "tuesday.css"), '[data-world="tuesday"]{}\n');
    write(path.join(f.src, "css", "worlds", "monday.css"), '[data-world="monday"]{}\n');
    write(path.join(f.src, "css", "long.css"), ".long{}\n");
    write(path.join(f.src, "css", "print.css"), "@media print{}\n");
    ok(f);
    const base = read(f, "static/w/base.css");
    const order = ["css/tokens.css", "css/base.css", "css/hud.css"].map((n) => base.indexOf(`/* site-src/${n} */`));
    assert.ok(order.every((i, n) => i >= 0 && (n === 0 || i > order[n - 1])), "first paint order");
    const worlds = read(f, "static/w/worlds.css");
    assert.ok(worlds.indexOf("worlds/monday.css") < worlds.indexOf("worlds/tuesday.css"));
    assert.ok(worlds.indexOf("worlds/tuesday.css") < worlds.indexOf("css/long.css"));
    assert.ok(fs.existsSync(path.join(f.out, "static", "w", "print.css")));
  });
});

describe("the parts found by where they lie", () => {
  test("return.html and pane.html are assembled when present, and pane.html must be noindex", () => {
    const f = fixture();
    write(path.join(f.src, "landing", "return.html"), '<aside class="return" hidden><div class="pane" data-truth="live">Welcome back.</div></aside>\n');
    ok(f);
    const html = read(f, "index.html");
    assert.ok(html.indexOf('class="return"') < html.indexOf('data-world="monday"'), "the return card stands before the worlds");
    edit(path.join(f.src, "landing", "frame.html"), "{{RETURN}}\n", "");
    assert.match(refused(f), /landing\/return\.html exists, so frame\.html holds \{\{RETURN\}\} once/);
    edit(path.join(f.src, "landing", "frame.html"), "<main>", "{{RETURN}}\n<main>");
    edit(path.join(f.src, "landing", "pane.html"), '<meta name="robots" content="noindex">\n', "");
    assert.match(refused(f), /pane\.html carries <meta name="robots" content="noindex">/);
  });

  test("pages, curl.txt, og and fonts pass through; _names and lab/ only reach the preview", () => {
    const f = fixture();
    write(path.join(f.src, "css", "pages.css"), "body{}\n");
    write(path.join(f.src, "pages", "compare", "index.html"), '<link rel="stylesheet" href="{{asset:pages.css}}">\n');
    write(path.join(f.src, "pages", "404.html"), "<p>Not here.</p>\n");
    write(path.join(f.src, "landing", "curl.txt"), "Seamless\n");
    write(path.join(f.src, "og", "og.png"), "png");
    write(path.join(f.src, "og", "card.html"), '<link rel="stylesheet" href="{{asset:base.css}}">\n');
    write(path.join(f.src, "fonts", "plex.woff2"), "font");
    write(path.join(f.src, "landing", "_plate.html"), '<link rel="stylesheet" href="{{asset:_debug.css}}">\n');
    write(path.join(f.src, "css", "_debug.css"), "*{outline:1px solid red}\n");
    write(path.join(f.src, "lab", "listen.html"), "<p>listen</p>\n");
    ok(f);
    const out = tree(f.out);
    assert.match(out["compare/index.html"].toString(), /href="\.\.\/static\/w\/pages\.css\?v=[0-9a-f]{8}"/);
    for (const k of ["404.html", "curl.txt", "static/og.png", "static/w/fonts/plex.woff2", "og/card.html", "_plate.html", "lab/listen.html", "static/w/_debug.css"]) {
      assert.ok(out[k], `the preview has no ${k}`);
    }
    fs.mkdirSync(f.docs, { recursive: true });
    const r = build("--src", f.src, "--publish", "--docs", f.docs);
    assert.equal(r.status, 0, r.stderr);
    const pub = tree(f.docs);
    for (const k of ["index.html", "404.html", "curl.txt", "static/og.png", "compare/index.html", "static/w/fonts/plex.woff2"]) {
      assert.ok(pub[k], `the published set has no ${k}`);
    }
    for (const k of ["og/card.html", "_plate.html", "lab/listen.html", "static/w/_debug.css", ".site-build"]) {
      assert.ok(!pub[k], `the published set has ${k}`);
    }
    assert.ok(!importMap(pub["index.html"].toString())["w/_debug.css"], "a preview-only file is in the published map");
  });
});

describe("--check, --publish and --out", () => {
  test("--check is a no-op, and says so, while docs/static/w/ does not exist", () => {
    const f = fixture();
    fs.mkdirSync(f.docs, { recursive: true });
    const r = build("--src", f.src, "--check", "--docs", f.docs);
    assert.equal(r.status, 0, r.stderr);
    assert.match(r.stdout, /static\/w does not exist yet, so there is nothing to compare/);
  });

  test("--check still refuses a broken tree before cutover", () => {
    const f = fixture();
    fs.mkdirSync(f.docs, { recursive: true });
    edit(W(f, "00-monday.html"), 'data-beat="monday.tell" data-truth="illustration"', 'data-beat="monday.tell"');
    const r = build("--src", f.src, "--check", "--docs", f.docs);
    assert.equal(r.status, 1);
    assert.match(r.stderr, /monday\.tell has no data-truth/);
  });

  test("after --publish, --check passes, and names a changed or a stray file", () => {
    const f = fixture();
    fs.mkdirSync(f.docs, { recursive: true });
    assert.equal(build("--src", f.src, "--publish", "--docs", f.docs).status, 0);
    let r = build("--src", f.src, "--check", "--docs", f.docs);
    assert.equal(r.status, 0, r.stderr);
    fs.appendFileSync(path.join(f.docs, "index.html"), "<!-- hand edit -->\n");
    fs.writeFileSync(path.join(f.docs, "static", "w", "old.js"), "\n");
    r = build("--src", f.src, "--check", "--docs", f.docs);
    assert.equal(r.status, 1);
    assert.match(r.stderr, /^  index\.html$/m);
    assert.match(r.stderr, /static\/w\/old\.js \(no source makes it\)/);
  });

  test("--out refuses a folder it did not write, and the repository's docs/", () => {
    const f = fixture();
    write(path.join(f.out, "keep.txt"), "mine\n");
    const r = build("--src", f.src, "--out", f.out);
    assert.equal(r.status, 1);
    assert.match(r.stderr, /holds files no build wrote/);
    assert.ok(fs.existsSync(path.join(f.out, "keep.txt")));
    const d = build("--src", f.src, "--out", path.join(ROOT, "docs", "w-preview"));
    assert.equal(d.status, 2);
    assert.match(d.stderr, /a preview tree never goes under docs\//);
  });
});
