/* Console data navigation: filters, sorts, time windows, GET searches, and
   owner mutation forms stay inside the current document. The server remains
   the single rendering source; this client fetches the next server-rendered
   page and morphs only the changed DOM into .main. Real links/forms remain as
   the no-JS fallback.

   window.SeamConsole also exposes the same morph to the SSE live refresher so
   every data refresh shares one no-reload path. */
(function () {
  'use strict';

  var inflight = null;
  var requestSeq = 0;
  var toastTimer = null;
  var currentViewURL = new URL(location.href);

  /* Held views. A server-versioned island names its version in data-live-v
     (the Knowledge sky's chart). A fetch of the page sends back the
     versions it holds (heldViews), and the server answers with only what
     changed since, using four markers the morph below understands:

       data-live-base   the version the answer was drawn against; it applies
                        only to a page still holding exactly that version.
       data-live-keep   this keyed node is unchanged: keep the current one.
       data-live-patch  only the listed keyed children changed: upsert them in
                        id order and leave the other children alone.
       data-live-gone   (a child of a patch) remove the child with this id.

     The markers describe the answer, never the page: none is copied onto the
     document. A page that turns out not to hold what the answer assumed
     throws StaleView; patchPage then forgets every held version, so the next
     fetch asks for the whole view. */
  var MARKERS = ['data-live-base', 'data-live-keep', 'data-live-patch', 'data-live-gone'];
  var MARKED = '[' + MARKERS.join('], [') + ']';
  function StaleView() { this.name = 'StaleView'; }
  function stale(error) { return error instanceof StaleView; }
  function marker(name) { return MARKERS.indexOf(name) >= 0; }
  function marked(node) {
    return node.nodeType === 1 && (node.matches(MARKED) || !!node.querySelector(MARKED));
  }

  function heldViews(headers) {
    var sky = document.querySelector('.main #sky[data-live-v]');
    if (sky) headers['X-Seam-Sky'] = sky.getAttribute('data-live-v');
    return headers;
  }
  // No server knows this version, so the next answer is whole.
  function forgetHeldViews() {
    document.querySelectorAll('.main [data-live-v]').forEach(function (el) { el.setAttribute('data-live-v', 'lost'); });
  }

  /* What the server last said. A live refresh draws the same view again, and
     most of it is the same each time. The page's scripts, meanwhile, have
     changed the nodes they look after: a clock's title, a chart cell's
     tooltip, a menu's roles. Compared with the page, the server's markup
     always differed there, so each refresh took those changes off and the
     scripts put them back: hundreds of writes for a view that had not
     changed.

     So a live refresh compares the server's markup with what the server said
     last time, not with the page. Each element of the page has a twin
     (told): the same element in the server's markup as it was last applied
     there. A live refresh then:

       - leaves an element and everything under it as the page has it, when
         the answer's element equals its twin (isEqualNode: the server says
         what it said last time);
       - leaves an element's attributes as the page has them, when the
         answer's attributes equal the twin's, and goes on into its children;
       - writes what changed, as before, everywhere else.

     Only a live refresh (source 'live') skips on the twins. A load the owner
     started, a query or a posted form, is drawn as the server says, whole,
     as before: a form just sent comes back empty. Every patch records them.

     The twins live in one tree: the last answer. An element the morph
     applies takes the answer's element as its twin; one it skips keeps its
     twin, which is moved into the answer in the equal element's place, so
     the answer before it holds nothing and goes. The page as it arrives is
     the first thing the server said: remember() twins it with a copy of
     itself when this script loads, before the scripts that load after it
     have changed anything. An element with no twin (one a script changed or
     made before this script ran) is morphed as before, once, and has one
     from then on.

     An answer drawn against a held view (the markers above) is the server's
     markup like any other: a stub that equals the stub before it says the
     same thing. When an answer turns out not to apply (StaleView), every
     twin is forgotten with the held views, and the whole answer that follows
     is morphed as before.

     A live refresh that changed nothing says nothing: patchPage sends
     seam:content-updated only when the morph wrote something, so the page's
     scripts do not enhance again a page that is as they left it. */
  var told = new WeakMap();   // an element of the page -> its twin in the server's last markup
  var tracking = false;       // patchPage is applying an answer: the twins follow it
  var lean = false;           // that answer is a live refresh: equal twins are skipped
  var writes = window.MutationObserver ? new MutationObserver(function () {}) : null;
  // twin pairs live, and every element under it, with the same element under
  // markup: the two are the same markup when this is called.
  function twin(live, markup) {
    var a = live.querySelectorAll('*');
    var b = markup.querySelectorAll('*');
    if (a.length !== b.length) return;
    told.set(live, markup);
    for (var i = 0; i < a.length; i++) told.set(a[i], b[i]);
  }
  // remember twins the page as it arrived. A script that loads before this
  // one may already have changed what it looks after, and those elements
  // then differ from the server's markup until their first morph. A page
  // that notes itself before any script runs (window.SeamArrived = { live:
  // its elements in document order, copy: a deep copy of root }) is twinned
  // with that note instead.
  function remember(root) {
    if (!root) return;
    var arrived = window.SeamArrived;
    var copies = arrived && arrived.copy ? arrived.copy.querySelectorAll('*') : null;
    if (!copies || !arrived.live || arrived.live.length !== copies.length) {
      twin(root, root.cloneNode(true));
      return;
    }
    told.set(root, arrived.copy);
    for (var i = 0; i < copies.length; i++) told.set(arrived.live[i], copies[i]);
    window.SeamArrived = null;
  }
  function sameAttrs(a, b) {
    var names = a.getAttributeNames();
    if (names.length !== b.getAttributeNames().length) return false;
    for (var i = 0; i < names.length; i++) {
      if (a.getAttribute(names[i]) !== b.getAttribute(names[i])) return false;
    }
    return true;
  }

  /* The build. The daemon names its build -- one digest over its static
     files (static.go) -- in each page's head (meta seamless-build), on each
     page and patch it draws (the X-Seam-Build header), and at the start of
     each live stream (sse.go, which layout.html hands here). An answer from
     another build is applied as usual, but this document keeps the stylesheet
     and scripts it loaded first, which may not match the markup the new build
     draws. So the page reveals its build notice, once, and announces the new
     build (seam:build-changed), once per build: layout.html reloads the page
     at the first moment nothing is in progress, and the notice's Reload, a
     plain link, is there until then. Nothing here reloads, navigates, or
     swaps a script. */
  var BUILD_HEADER = 'X-Seam-Build';
  function buildOf(doc) {
    var meta = doc.querySelector('meta[name="seamless-build"]');
    return meta ? meta.getAttribute('content') : '';
  }
  var pageBuild = buildOf(document);
  var announcedBuild = '';
  function noticeBuild(answerBuild) {
    if (!pageBuild || !answerBuild || answerBuild === pageBuild) return;
    var card = document.querySelector('#build-notice .build-notice-card');
    if (card && card.hidden) card.hidden = false;
    if (answerBuild === announcedBuild) return;
    announcedBuild = answerBuild;
    document.dispatchEvent(new CustomEvent('seam:build-changed', { detail: { build: answerBuild } }));
  }

  /* Moves. The server may draw a keyed element under another parent than
     before: a plan's step in the next column. The element itself then goes
     there and is morphed there, so its open details and what is typed in it
     stay. survey notes what can move: the region's own elements, never one
     outside it or in a part a script keeps (data-live-skip), whose id stands
     once on the page's side and once on the answer's. take hands each out
     once. drop leaves in place what holds one still to be asked for, and
     settle removes it. moveBefore keeps the focus and the selection; settle
     gives them back where a browser has no moveBefore. */
  var moving = {};        // key -> the element of the region the answer has too
  var parked = new Set(); // dropped, and holding one of them
  var refocus = null;
  function once(root) {
    var seen = {};
    root.querySelectorAll('[id]:not([id=""])').forEach(function (el) {
      var key = keyOf(el);
      seen[key] = key in seen || el.matches(MARKED) ? null : el;
    });
    return seen;
  }
  function survey(from, to) {
    var there = once(to);
    var here = once(from);
    Object.keys(here).forEach(function (key) {
      if (here[key] && there[key] && !here[key].parentNode.closest('[data-live-skip]')) moving[key] = here[key];
    });
    var el = document.activeElement;
    var start = el && el.selectionStart;
    var end = el && el.selectionEnd;
    refocus = function () {
      if (!el || !el.isConnected || el === document.activeElement) return;
      el.focus({ preventScroll: true });
      if (typeof start === 'number') el.setSelectionRange(start, end);
    };
  }
  function settle() {
    parked.forEach(function (node) { node.remove(); });
    parked.clear();
    moving = {};
    refocus();
  }
  function take(key) {
    var el = moving[key];
    delete moving[key];
    parked.delete(el);
    return el;
  }
  function move(parent, el, before) {
    if (parent.moveBefore) parent.moveBefore(el, before);
    else parent.insertBefore(el, before);
  }
  function drop(node) {
    if (Object.keys(moving).some(function (key) { return node.contains(moving[key]); })) parked.add(node);
    else node.remove();
  }
  function unparked(node) {
    while (node && parked.has(node)) node = node.nextSibling;
    return node;
  }
  // build puts a copy of the answer's node in the page, and what the page
  // already has of it in the copy.
  function build(parent, node, before) {
    var copy = parent.insertBefore(inserted(node), before);
    if (copy.nodeType !== 1) return;
    var drawn = node.querySelectorAll('[id]');
    copy.querySelectorAll('[id]').forEach(function (el, i) {
      var own = copy.contains(el) && take(keyOf(el));
      if (!own) return;
      move(el.parentNode, own, el);
      el.remove();
      morphNode(own, drawn[i]);
    });
  }
  function morph(from, to) {
    survey(from, to);
    try { morphNode(from, to); } finally { settle(); }
  }

  function imported(node) { return document.importNode(node, true); }
  function inserted(node) {
    // An answer drawn against a held view only ever refers to nodes the page
    // has; one this page lacks means it does not hold that view.
    if (marked(node)) throw new StaleView();
    var copy = imported(node);
    if (copy.nodeType === 1) {
      if (tracking) twin(copy, node);
      copy.classList.add('live-in');
    }
    return copy;
  }
  function keyOf(node) {
    return node.nodeType === 1 && node.id ? node.nodeName + '#' + node.id : null;
  }
  function syncAttrs(from, to) {
    var targetAttrs = to.attributes;
    var currentAttrs = from.attributes;
    var i;
    var attr;
    for (i = 0; i < targetAttrs.length; i++) {
      attr = targetAttrs[i];
      if (marker(attr.name)) continue;
      if (from.getAttribute(attr.name) !== attr.value) from.setAttribute(attr.name, attr.value);
    }
    for (i = currentAttrs.length - 1; i >= 0; i--) {
      attr = currentAttrs[i];
      if (to.hasAttribute(attr.name)) continue;
      if (attr.name === 'open' && from.nodeName === 'DETAILS') continue;
      if (attr.name === 'inert') continue; // shell.js's: the page behind an open sheet or drawer
      from.removeAttribute(attr.name);
    }
  }
  function syncControl(from, to) {
    if (from.nodeName === 'INPUT') {
      if (from.type !== 'file' && from.value !== to.value) from.value = to.value;
      if ((from.type === 'checkbox' || from.type === 'radio') && from.checked !== to.checked) from.checked = to.checked;
    } else if (from.nodeName === 'TEXTAREA') {
      if (from.value !== to.value) from.value = to.value;
    } else if (from.nodeName === 'SELECT') {
      if (from.value !== to.value) from.value = to.value;
    }
  }
  function morphNode(from, to) {
    if (from.nodeType !== to.nodeType ||
        (from.nodeType === 1 && from.nodeName !== to.nodeName)) {
      build(from.parentNode, to, from);
      drop(from);
      return;
    }
    if (from.nodeType !== 1) {
      if (from.nodeValue !== to.nodeValue) from.nodeValue = to.nodeValue;
      return;
    }
    if (from.hasAttribute('data-live-skip')) return;
    if (to.hasAttribute('data-live-base') && to.getAttribute('data-live-base') !== from.getAttribute('data-live-v')) throw new StaleView();
    // The twin: what the server said here last time (see told). Outside
    // patchPage the markup is no answer, and the element's twin goes.
    var before = lean ? told.get(from) : null;
    if (before && before.isEqualNode(to)) {
      to.replaceWith(before);
      return;
    }
    if (tracking) told.set(from, to);
    else told.delete(from);
    if (to.hasAttribute('data-live-keep') || to.hasAttribute('data-live-patch')) {
      // A stub must land on the node it names, never on whatever unkeyed
      // node happens to stand in its place.
      if (keyOf(from) !== keyOf(to)) throw new StaleView();
      if (to.hasAttribute('data-live-keep')) return;
      syncAttrs(from, to);
      patchChildren(from, to);
      return;
    }
    if (!before || !sameAttrs(before, to)) syncAttrs(from, to);
    morphChildren(from, to);
    syncControl(from, to);
  }
  // patchChildren applies a data-live-patch answer: every child it carries is
  // keyed; a gone stub removes its namesake, a known child morphs in place,
  // and a new one goes in id order (the order the server keeps them in). The
  // children it does not mention are unchanged and stay as they are.
  function patchChildren(from, to) {
    var next;
    for (var fresh = to.firstElementChild; fresh; fresh = next) {
      next = fresh.nextElementSibling; // the morph may put fresh's twin in its place
      if (!fresh.id) throw new StaleView();
      var current = document.getElementById(fresh.id);
      if (current && current.parentNode !== from) throw new StaleView();
      if (fresh.hasAttribute('data-live-gone')) {
        if (current) from.removeChild(current);
      } else if (current) {
        morphNode(current, fresh);
      } else {
        build(from, fresh, childAfter(from, fresh.id));
      }
    }
  }
  function childAfter(parent, id) {
    for (var child = parent.firstElementChild; child; child = child.nextElementSibling) {
      if (child.id > id) return child;
    }
    return null;
  }
  function morphChildren(from, to) {
    var stays = {};
    var keyed = {};
    var child;
    var after;
    var key;
    for (child = to.firstChild; child; child = child.nextSibling) stays[keyOf(child)] = true;
    // A keyed child that no longer stands here goes first, and so does the
    // blank text before a match (below): with either in the way every row
    // after it would move.
    for (child = from.firstChild; child; child = after) {
      after = child.nextSibling;
      key = keyOf(child);
      if (key && stays[key]) keyed[key] = child;
      else if (key) drop(child);
    }

    var oldChild = unparked(from.firstChild);
    function step() {
      var node = oldChild;
      oldChild = unparked(node.nextSibling);
      return node;
    }
    var newChild = to.firstChild;
    while (newChild) {
      var nextNew = newChild.nextSibling;
      key = keyOf(newChild);
      var match = key && (keyed[key] || take(key));
      if (match) {
        delete keyed[key];
        while (oldChild && oldChild.nodeType === 3 && !oldChild.nodeValue.trim()) step().remove();
        if (match === oldChild) step();
        else move(from, match, oldChild);
        morphNode(match, newChild);
      } else if (oldChild && !keyOf(oldChild) && oldChild.nodeType === newChild.nodeType && oldChild.nodeName === newChild.nodeName) {
        morphNode(step(), newChild);
      } else {
        build(from, newChild, oldChild);
      }
      newChild = nextNew;
    }
    while (oldChild) drop(step());
  }

  function stripAnimations() {
    setTimeout(function () {
      document.querySelectorAll('.live-in, nav.nav .count.bump').forEach(function (el) {
        el.classList.remove('live-in', 'bump');
      });
    }, 600);
  }

  // navShape is the sidebar's link set, with the count of the row that says how
  // much the levels above add. It is stable across ordinary navigation and
  // changes only when an optional feature is toggled in Settings and its
  // entries appear or disappear.
  function navShape(nav) {
    return Array.prototype.map.call(nav.querySelectorAll('a'), function (link) {
      return link.getAttribute('href') + (link.hasAttribute('data-more') ? link.textContent : '');
    }).join('\n');
  }

  // syncNav keeps the sidebar in step with the fetched document. Each link's
  // badge and the active marker are patched in place, because that is what
  // preserves the count bump. A queue's badge is drawn only while something
  // waits (screens.go), so a link gains or loses its badge with the link set
  // unchanged: syncCount adds, updates or removes it. The nav's own attributes
  // follow too -- data-waiting lights the phone bar's menu button. A changed
  // link set is a structural change the in-place patch cannot express -- the
  // two node lists no longer line up index by index -- so the whole nav is
  // morphed instead. Without that branch, switching an optional feature off
  // in Settings would leave the sidebar offering its screens until the next
  // full page load, and switching one on would hide them just as long.
  function syncNav(currentNav, freshNav) {
    offNav = null;
    if (navShape(currentNav) !== navShape(freshNav)) {
      morphNode(currentNav, freshNav);
      return;
    }
    syncAttrs(currentNav, freshNav);
    var freshLinks = freshNav.querySelectorAll('a');
    var currentLinks = currentNav.querySelectorAll('a');
    for (var j = 0; j < currentLinks.length; j++) {
      currentLinks[j].classList.toggle('active', freshLinks[j].classList.contains('active'));
      syncCurrent(currentLinks[j], freshLinks[j]);
      syncCount(currentLinks[j], freshLinks[j]);
    }
  }
  // syncCurrent: the page shown is said (aria-current), not only drawn. It
  // writes only a change, so a refresh that moved nothing writes nothing.
  function syncCurrent(link, freshLink) {
    var current = freshLink.getAttribute('aria-current');
    if (link.getAttribute('aria-current') === current) return;
    if (current) link.setAttribute('aria-current', current);
    else link.removeAttribute('aria-current');
  }
  function bump(count) {
    count.classList.remove('bump');
    void count.offsetWidth;
    count.classList.add('bump');
  }
  function syncCount(link, freshLink) {
    var current = link.querySelector('.count');
    var fresh = freshLink.querySelector('.count');
    if (!fresh) {
      if (current) current.remove();
      return;
    }
    if (!current) {
      bump(link.appendChild(imported(fresh)));
      return;
    }
    var changed = current.textContent !== fresh.textContent;
    syncAttrs(current, fresh);
    if (!changed) return;
    current.textContent = fresh.textContent;
    bump(current);
  }

  // syncBadges applies the sidebar's badges as the event stream carries them
  // (sse.go's counts frame; layout.html hands it here), so a page that does
  // not draw itself again for an event still shows the right counts. The
  // frame holds the sidebar links that can carry a badge, each as the
  // server draws it, and whether the nav is marked waiting. This applies
  // them and decides nothing: a link's badge, or its absence, is taken as it
  // is drawn (syncCount), whatever its kind. A link this sidebar does not
  // have is left for the next patch, which carries the whole nav; until then
  // offNav holds it, and what waits there counts.
  function syncBadges(frame) {
    var nav = document.querySelector('nav.nav');
    if (!nav || !frame || typeof frame.links !== 'string') return;
    var holder = document.createElement('template');
    holder.innerHTML = frame.links;
    var links = nav.querySelectorAll('a[href]');
    Array.prototype.forEach.call(holder.content.querySelectorAll('a[href]'), function (fresh) {
      for (var i = 0; i < links.length; i++) {
        if (links[i].getAttribute('href') !== fresh.getAttribute('href')) continue;
        syncCount(links[i], fresh);
        fresh.remove();
        return;
      }
    });
    offNav = holder.content;
    if (nav.hasAttribute('data-waiting') !== !!frame.waiting) nav.toggleAttribute('data-waiting', !!frame.waiting);
    sayWaiting();
    stripAnimations();
    if (line && !heard) line.postMessage(frame);
    learn(frame.needs || {});
  }

  /* What waits, said aloud (#live-say): one polite line when the sidebar's
     queue badges, added up (Home's count), change. Read
     off the nav (and offNav) after a patch or a counts frame; silent while it
     stands. */
  var offNav = null; // the last frame's links that this sidebar has no row for
  function waitingNow() {
    var total = 0;
    function add(count) { total += parseInt(count.textContent, 10) || 0; }
    document.querySelectorAll('nav.nav .count[data-badge="queue"]').forEach(add);
    if (offNav) offNav.querySelectorAll('.count[data-badge="queue"]').forEach(add);
    return total;
  }
  var waiting = waitingNow();
  function sayWaiting() {
    var now = waitingNow();
    if (now === waiting) return;
    waiting = now;
    tabTitle();
    attend();
    var say = document.getElementById('live-say');
    if (say) say.textContent = now ? 'Needs you: ' + now + '.' : 'Nothing waits on you.';
  }

  /* The tab says it too: "(3) Home · Seamless". pageName is the page's own
     title and never holds the count: whatever sets it (a patch, the library's
     reader) or reads it (the recent pages, the panel's way back) asks here. */
  var pageName = document.title;
  function tabTitle(name) {
    if (name) pageName = name;
    var shown = (waiting ? '(' + waiting + ') ' : '') + pageName;
    if (document.title !== shown) document.title = shown;
    return pageName;
  }

  /* The page's part of static/attention.js, which says what waits beyond this
     page: news is how many of each kind waited, each time that changed, and
     line carries every counts frame to the browser's other console tabs and
     answers one that asks whether a console tab is in sight. SeamAttend
     (layout.html) loads the file, or tells it to look: once something waits,
     as the news moves, and as the page goes out of sight. */
  var news = [];
  var line = null;
  var heard = false; // the frame at hand came over the line
  var attend = window.SeamAttend || function () {};
  function learn(needs) {
    var last = news[news.length - 1];
    if (last && JSON.stringify(last.needs) === JSON.stringify(needs)) return;
    news.push({ at: Date.now(), needs: needs });
    if (last) attend();
  }
  function listen() {
    if (document.hidden) attend();
    if (!window.BroadcastChannel) return;
    line = new BroadcastChannel('seamless-counts');
    line.onmessage = function (event) {
      if (event.data === 'seen?') { if (!document.hidden) line.postMessage('seen'); return; }
      heard = true;
      try { syncBadges(event.data); } finally { heard = false; }
    };
  }
  listen();
  if (waiting) { tabTitle(); attend(); }
  var left = false; // hidden comes after pagehide too, and a page being left asks for nothing
  document.addEventListener('visibilitychange', function () { if (document.hidden && !left) attend(); });
  window.addEventListener('pagehide', function () { left = true; if (line) line.close(); line = null; });
  window.addEventListener('pageshow', function (event) { left = false; if (event.persisted) listen(); });

  /* The live watch: what layout.html's live script asks about the stream it
     holds (it keeps the stream, the counters and the refresh; the frames are
     read here, so a page carries a few lines for it).

     The groups of event that change nothing on the view shown are named on
     its main element (data-live-quiet, screen_events.go). Every patch answer
     carries that element and the morph syncs it, so the list is always the
     one drawn with the view: after an in-place load it is the new view's.
     It counts only while the address is the one that view was drawn for
     (currentViewURL) and the view is whole: with a load in flight after
     Back, after the library reader has moved the address by itself, or
     after a morph that stopped part way, every event changes the page, as
     before. watch() returns:

       shows(row)         whether the event on that stream row changes the
                          view shown. A row with no group does.
       join(stream, late) reads the stream's two page frames (sse.go). The
                          counts frame goes to syncBadges. For the recent
                          frame of the first stream the document joins,
                          late(n) is called when the document missed n kinds
                          of news because it was drawn before them. Never on
                          a page that keeps itself live.
       caughtUp()         the page caught up after a gap: the next recent
                          frame has nothing to tell it.

     Whether a document was drawn before an event is worked out without
     comparing two clocks. The recent frame gives the server's time now and
     the time of each group's newest event; this browser knows how long ago
     the document was asked for (drawnAgo); the difference is counted on the
     server's clock. A document the browser prefetched was asked for when its
     link was first hovered, which the page before it noted (noteLink); its
     own timing says nothing of that. A document whose age cannot be told (a
     prefetch nobody noted, a cached copy) counts as late. */
  var PREFETCH_LIFE = 5 * 60 * 1000; // how long a browser may keep a prefetched page
  var HOVERED = 'seamless-hovered';
  var noted = {};
  function address(href) { return href.split('#')[0]; }
  function hovered() {
    try { return JSON.parse(sessionStorage.getItem(HOVERED)) || {}; } catch (e) { return {}; }
  }
  // noteLink keeps, for this tab, when each console link was first pointed
  // at: no earlier than that can the browser have prefetched its page.
  function noteLink(event) {
    var a = event.target && event.target.closest ? event.target.closest('a[href]') : null;
    if (!a || a.origin !== location.origin || !a.pathname || a.pathname.indexOf('/console/') !== 0) return;
    var key = address(a.href);
    if (noted[key]) return;
    noted[key] = true;
    var now = Date.now();
    var map = hovered();
    var keys = Object.keys(map).filter(function (k) { return now - map[k] < PREFETCH_LIFE; });
    keys.sort(function (x, y) { return map[y] - map[x]; });
    var kept = {};
    keys.slice(0, 40).forEach(function (k) { kept[k] = map[k]; });
    if (!kept[key]) kept[key] = now;
    try { sessionStorage.setItem(HOVERED, JSON.stringify(kept)); } catch (e) {}
  }
  document.addEventListener('pointerover', noteLink, { passive: true });
  document.addEventListener('pointerdown', noteLink, { passive: true });
  // drawnAgo is how long ago, on this browser's clock, this document was
  // asked for; -1 when that cannot be told.
  function drawnAgo() {
    var entry = window.performance && performance.getEntriesByType ? performance.getEntriesByType('navigation')[0] : null;
    if (!entry) return -1;
    if (entry.deliveryType === 'navigational-prefetch') {
      var at = hovered()[address(location.href)];
      return at && Date.now() - at < PREFETCH_LIFE ? Date.now() - at : -1;
    }
    if (entry.deliveryType === 'cache' || !(entry.requestStart > 0)) return -1;
    return performance.now() - entry.requestStart;
  }
  function lateCount(frame, shows) {
    var ago = drawnAgo();
    if (ago < 0) return 1;
    var since = frame.now - ago - 50;
    if (frame.from && since < frame.from) return 1;
    var late = frame.other >= since ? 1 : 0;
    for (var group in frame.groups) {
      if (frame.groups[group] >= since && shows({ group: group })) late++;
    }
    return late;
  }
  var torn = false; // a morph stopped part way: the view is not one the server drew
  // quietGroups is the list on the view shown; null when the address is not
  // that view's, or the view is torn.
  function quietGroups() {
    if (torn || location.pathname !== currentViewURL.pathname) return null;
    var main = document.querySelector('.main');
    var list = main && main.getAttribute('data-live-quiet');
    return list ? list.split(' ') : [];
  }
  function watch() {
    var level = false; // this document is level with a stream: it joined one in time, or caught up
    function shows(row) {
      var quiet = quietGroups();
      return !quiet || !row || quiet.indexOf(row.group) < 0;
    }
    return {
      shows: shows,
      caughtUp: function () { level = true; },
      join: function (stream, late) {
        stream.addEventListener('counts', function (ev) {
          try { syncBadges(JSON.parse(ev.data)); } catch (e) {}
        });
        stream.addEventListener('recent', function (ev) {
          if (level) return;
          level = true;
          if (window.SEAM_NO_LIVE_REFRESH) return;
          var missed = 1; // a frame that cannot be read says nothing: count as late
          try { missed = lateCount(JSON.parse(ev.data), shows); } catch (e) {}
          if (missed) late(missed);
        });
      }
    };
  }

  // patchPage morphs a fetched console document into this one. build is the
  // answer's X-Seam-Build header when the caller read one (load); a caller
  // that hands over only the document (the live refresh in layout.html, a
  // page script's own redraw) is compared by the patch's own head.
  /* A screen's own stylesheet (static/screen-<name>.css) is linked in the
     head of the page that draws it and of every answer fetched here. A load
     that lands on another screen adds the ones this document lacks, by file
     name whatever the version, and a navigation draws once they are read. */
  function sheetName(link) { return (link.getAttribute('href') || '').split('?')[0]; }
  function adoptStyles(doc) {
    var held = {}, waits = [];
    document.querySelectorAll('head link[rel="stylesheet"]').forEach(function (link) { held[sheetName(link)] = true; });
    doc.querySelectorAll('head link[rel="stylesheet"]').forEach(function (link) {
      var name = sheetName(link);
      if (!name || held[name]) return;
      held[name] = true;
      var added = document.importNode(link, true);
      waits.push(new Promise(function (done) { added.onload = added.onerror = done; setTimeout(done, 1500); }));
      document.head.appendChild(added);
    });
    return Promise.all(waits);
  }

  function patchPage(doc, source, build) {
    var freshMain = doc.querySelector('.main');
    var currentMain = document.querySelector('.main');
    var freshNav = doc.querySelector('nav.nav');
    var currentNav = document.querySelector('nav.nav');
    if (!freshMain || !currentMain || !freshNav || !currentNav) return false;
    noticeBuild(build || buildOf(doc));
    adoptStyles(doc);

    // The answer is what the server says now: the twins follow it (see
    // told). Only a live refresh skips on them, and only a live refresh is
    // watched for whether it wrote anything at all.
    tracking = true;
    lean = source === 'live';
    var watched = lean && writes;
    if (watched) writes.observe(document.documentElement, { attributes: true, childList: true, characterData: true, subtree: true });
    survey(currentMain, freshMain);
    try {
      morphNode(currentMain, freshMain);
    } catch (error) {
      tracking = lean = false;
      settle();
      // The morph stopped part way: no twin can be trusted to say what the
      // page holds, so the next answer is morphed whole, and the view is
      // torn until one lands.
      told = new WeakMap();
      torn = true;
      // An answer drawn against a held view cannot stand in for the page: if
      // it does not apply, forget the held views and let the caller fetch the
      // whole view. The morph may have stopped part way, which that fetch
      // repairs.
      if (stale(error) || marked(freshMain)) {
        if (watched) writes.disconnect();
        forgetHeldViews();
        throw stale(error) ? error : new StaleView();
      }
      // A morph edge case still stays inside this document. Replace only the
      // view contents with the fully rendered response; never reload the page.
      var children = Array.prototype.slice.call(freshMain.childNodes).map(function (node) { return imported(node); });
      currentMain.replaceChildren.apply(currentMain, children);
    }
    tracking = lean = false;
    torn = false;
    settle();
    syncNav(currentNav, freshNav);
    sayWaiting();
    // The account row names the console level: a level switch must reach it
    // too. Only its copy is morphed -- the theme toggle beside it keeps the
    // label its own script manages.
    var freshAccount = doc.querySelector('.side-foot .account-copy');
    var currentAccount = document.querySelector('.side-foot .account-copy');
    if (freshAccount && currentAccount) morphNode(currentAccount, freshAccount);
    // The "by Arctop" byline under the brand, and the brand's title, follow
    // Settings > Experience: a save there shows or hides them in place. Only
    // their attributes change (hidden, title).
    ['.side-head .brand', '.sidebar .brand-by'].forEach(function (selector) {
      var fresh = doc.querySelector(selector);
      var current = document.querySelector(selector);
      if (fresh && current) syncAttrs(current, fresh);
    });
    if (doc.title) tabTitle(doc.title);
    if (watched) {
      var wrote = writes.takeRecords().length > 0;
      writes.disconnect();
      if (!wrote) return true;
    }
    try {
      if (window.IX && window.IX.enhance) window.IX.enhance(currentMain);
    } catch (e) {}
    document.dispatchEvent(new CustomEvent('seam:content-updated', {
      detail: { source: source || 'data' }
    }));
    stripAnimations();
    return true;
  }

  /* The toast (#live-toast, layout.html), and the page's half of the decision
     contract (follow.go). flash(message, tone, action): tone 'error' marks a
     failure; action, when given, is {label, run}: a button after the words
     that takes the toast down and runs it (Undo, Try again, Copy again). The
     toast keeps role=status, and its button is a real one, in the tab order.
     A toast with an action stays ACTION_MS (flash.ACTION_MS, for a script
     whose own second chance lasts as long); any toast stays while the
     pointer or focus is on it, and goes soon after focus leaves it.

     flash is for the owner's own acts, and shows at once. An event has its
     say through tell({text, href, label}), with a link to the screen that acts
     on it unless that is this page: it waits while a toast is up, an Undo above
     all, then they show one by one in the order they came, the same words once.
     One that an act took down early is said again.

     A decision that can be taken back names its undo on its answer
     (X-Seam-Undo): load() hands it to offerUndo, and the notice that follows
     carries Undo as its action. Undo posts the named fields to the named
     route through load() and ends as every in-place POST does, with
     seam:submitted (no form); its own answer offers none. An error, or a
     landing that says nothing, drops the offer.

     The toast never sits on a reader's decision bar (button[data-reader-key],
     the Gardener's Apply and Dismiss): it rises above the nearest box around
     them pinned to a bottom edge, else their footer, else their row, and
     follows it while the page scrolls. */
  var TOAST_MS = 2600;
  var ACTION_MS = 8000;
  var TOAST_LINGER_MS = 1500;
  var UNDO_HEADER = 'X-Seam-Undo';
  var TOAST_BARS = '.main button[data-reader-key]';
  var TOAST_GAP = 12;
  var offered = null; // the Undo the last decision's answer named, until its notice shows
  var unsaid = [];    // what events have to say, while a toast is up
  var saying = null;  // the event whose toast is up
  function offerUndo(raw) {
    offered = null;
    if (!raw) return;
    var undo;
    try { undo = new URL(raw, location.href); } catch (e) { return; }
    if (undo.origin !== location.origin || undo.pathname.indexOf('/console/') !== 0) return;
    offered = {
      label: 'Undo',
      run: function () {
        var outcome = {};
        load(undo.pathname, { method: 'POST', body: new URLSearchParams(undo.search), history: 'replace', source: 'mutation', undoing: true, outcome: outcome })
          .then(function (landed) {
            if (landed === null) return;
            document.dispatchEvent(new CustomEvent('seam:submitted', {
              detail: { form: null, ok: landed === true && !outcome.error, error: outcome.error || '' }
            }));
          });
      }
    };
  }
  function toastBar(button) {
    var row = button.form && button.form.parentNode ? button.form.parentNode : button.parentNode;
    for (var el = row; el && el.nodeType === 1 && !el.classList.contains('main'); el = el.parentNode) {
      var style = getComputedStyle(el);
      if ((style.position === 'sticky' || style.position === 'fixed') && style.bottom !== 'auto') return el;
    }
    return button.closest('.main footer') || row;
  }
  function liftToast(toast) {
    if (toast.hidden) return;
    if (toast.style.bottom) toast.style.bottom = '';
    var box = toast.getBoundingClientRect();
    var top = Infinity; // the top edge of the highest bar the toast would touch
    Array.prototype.forEach.call(document.querySelectorAll(TOAST_BARS), function (button) {
      var bar = toastBar(button).getBoundingClientRect();
      if (!bar.width || bar.right <= box.left || bar.left >= box.right) return;
      if (bar.bottom <= box.top - TOAST_GAP || bar.top >= box.bottom + TOAST_GAP) return;
      top = Math.min(top, bar.top);
    });
    // Lifted only while the whole toast still fits under the top edge.
    if (top - TOAST_GAP - box.height > 8 && top < Infinity) {
      toast.style.bottom = Math.round(window.innerHeight - top + TOAST_GAP) + 'px';
    }
  }
  function holdToast(toast, ms) {
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(function () {
      toastTimer = null;
      if (toast.matches(':hover, :focus-within')) { holdToast(toast, TOAST_LINGER_MS); return; }
      dropToast(toast);
    }, ms);
  }
  function dropToast(toast) {
    if (toastTimer) { clearTimeout(toastTimer); toastTimer = null; }
    toast.classList.remove('show');
    setTimeout(function () {
      if (toast.classList.contains('show')) return;
      toast.hidden = true;
      sayNext();
    }, 300);
  }
  function tell(event) {
    if (!unsaid.some(function (other) { return other.text === event.text; })) unsaid.push(event);
    sayNext();
  }
  function sayNext() {
    var toast = document.getElementById('live-toast');
    if (!toast || !toast.hidden || !unsaid.length) return;
    var event = unsaid.shift();
    flash(event.text, 'ok', event.href && location.pathname !== event.href ? event : null, event);
  }
  function flash(message, tone, action, event) {
    var toast = document.getElementById('live-toast');
    // The Undo a decision's answer named goes with the notice that follows it.
    if (!event) {
      if (!action && tone !== 'error') action = offered;
      offered = null;
    }
    if (!toast) return;
    if (saying && !toast.hidden && Date.now() - saying.at < TOAST_MS) unsaid.unshift(saying.event);
    saying = event ? { event: event, at: Date.now() } : null;
    toast.textContent = message;
    var button = null;
    if (action && action.href) {
      var link = document.createElement('a');
      link.href = action.href;
      link.textContent = action.label;
      toast.appendChild(document.createTextNode(' '));
      toast.appendChild(link);
    }
    if (action && action.label && typeof action.run === 'function') {
      button = document.createElement('button');
      button.type = 'button';
      button.className = 'toast-action';
      button.setAttribute('aria-keyshortcuts', 'z');
      button.textContent = action.label;
      button.addEventListener('click', function () {
        dropToast(toast);
        action.run();
      });
      toast.appendChild(document.createTextNode(' '));
      toast.appendChild(button);
    }
    toast.hidden = false;
    toast.classList.toggle('error', tone === 'error');
    toast.classList.remove('show');
    void toast.offsetWidth;
    toast.classList.add('show');
    liftToast(toast);
    requestAnimationFrame(function () { liftToast(toast); });
    holdToast(toast, button || (event && event.href) ? ACTION_MS : TOAST_MS);
  }
  flash.ACTION_MS = ACTION_MS;
  (function () {
    var toast = document.getElementById('live-toast');
    if (!toast) return;
    toast.addEventListener('focusout', function (event) {
      if (!toast.contains(event.relatedTarget) && toast.classList.contains('show')) holdToast(toast, TOAST_LINGER_MS);
    });
    // The bar the toast stands clear of moves with the page: follow it.
    var due = 0;
    function follow() {
      if (due || toast.hidden) return;
      due = requestAnimationFrame(function () { due = 0; liftToast(toast); });
    }
    window.addEventListener('scroll', follow, { passive: true, capture: true });
    window.addEventListener('resize', follow);
    // An in-place POST that ended with no notice leaves no offer behind.
    document.addEventListener('seam:submitted', function () { offered = null; });
  })();

  function setBusy(on) {
    var main = document.querySelector('.main');
    if (!main) return;
    if (on) main.setAttribute('aria-busy', 'true');
    else main.removeAttribute('aria-busy');
  }

  function canonicalURL(doc, fallback) {
    var auto = doc.querySelector('.main .lib-layout[data-auto-url]');
    var raw = auto && auto.getAttribute('data-auto-url');
    try { return new URL(raw || fallback, location.origin).href; }
    catch (e) { return fallback; }
  }

  function load(rawURL, options) {
    options = options || {};
    var target;
    try { target = new URL(rawURL, location.href); }
    catch (e) { flash('Could not open that view.', 'error'); return Promise.resolve(false); }

    var method = (options.method || 'GET').toUpperCase();
    var mutation = method !== 'GET';
    // outcome, when the caller passes one, learns why a load did not land:
    // the server's ?error= sentence, or this client's own.
    var outcome = options.outcome || {};
    if (inflight && inflight.mutation) {
      outcome.error = 'Another update is still in progress.';
      flash(outcome.error, 'error');
      return Promise.resolve(false);
    }
    if (inflight && inflight.controller) inflight.controller.abort();
    var controller = window.AbortController ? new AbortController() : null;
    inflight = { controller: controller, mutation: mutation };
    var seq = ++requestSeq;
    setBusy(true);

    var headers = { Accept: 'text/html', 'X-Seam-Partial': '1' };
    // A mutation is answered whole: a stale answer is retried, and a POST
    // must never be sent twice.
    if (!mutation) heldViews(headers);
    // fetch() follows a redirect out of sight, and a Response's url never
    // carries a fragment. So a mutation asks the server to name where its
    // redirect goes, #anchor included (follow.go), and follows it here with
    // one GET, which is answered whole too.
    if (mutation) headers['X-Seam-Follow'] = '1';
    // landing is where this load is going, fragment included: the URL asked
    // for, or the place a mutation's redirect names. shown is the view on the
    // page now: a load that only draws it again keeps the scroll where it is.
    var landing = target;
    var shown = currentViewURL.href;
    // posted is where a mutation's answer sent us: it was made, or refused in
    // ?error='s words, whatever becomes of the GET after it.
    var posted = options.posted || null;
    var signal = controller ? controller.signal : undefined;
    return fetch(target.href, {
      method: method,
      body: method === 'GET' || method === 'HEAD' ? undefined : options.body,
      credentials: 'same-origin',
      headers: headers,
      signal: signal
    }).then(function (response) {
      var named = mutation ? response.headers.get('X-Seam-Location') : null;
      // A decision's answer may name its undo (the toast); an Undo's does not.
      if (mutation) offerUndo(options.undoing ? '' : response.headers.get(UNDO_HEADER));
      if (!named) return response;
      landing = new URL(named, target.href);
      if (!landing.hash) landing.hash = target.hash;
      if (landing.origin !== location.origin) throw new Error('redirect away from the console');
      posted = landing;
      return fetch(landing.href, {
        credentials: 'same-origin',
        headers: { Accept: 'text/html', 'X-Seam-Partial': '1' },
        signal: signal
      });
    }).then(function (response) {
      var finalURL = new URL(response.url || landing.href, location.href);
      // response.url never carries the fragment: keep landing's. A redirect
      // that names no fragment of its own keeps the one asked for, as a
      // browser's does.
      finalURL.hash = landing.hash;
      if (finalURL.pathname === '/console/login') {
        location.assign(finalURL.href);
        return null;
      }
      if (!response.ok) {
        outcome.error = 'Seamless answered with an error (HTTP ' + response.status + ').';
        throw new Error('http ' + response.status);
      }
      outcome.error = finalURL.searchParams.get('error') || '';
      var build = response.headers.get(BUILD_HEADER);
      return response.text().then(function (html) {
        var doc = new DOMParser().parseFromString(html, 'text/html');
        return (seq === requestSeq && doc.querySelector('.sidebar') ? adoptStyles(doc) : Promise.resolve()).then(function () { return doc; });
      }).then(function (doc) {
        if (seq !== requestSeq) return false;
        if (!doc.querySelector('.sidebar') || !patchPage(doc, options.source || 'query', build)) {
          throw new Error('invalid console document');
        }
        var nextURL = canonicalURL(doc, finalURL.href);
        var canonical = new URL(nextURL, location.href);
        if (!canonical.hash) canonical.hash = finalURL.hash;
        // A flash is one-shot: shell.js has just shown it from the page drawn
        // (and stripped it from the entry the page was on), so the address
        // kept in history never carries it. Kept, the next live refresh,
        // which fetches location.href, would say it again.
        ['notice', 'error'].forEach(function (key) {
          if (canonical.searchParams.has(key)) canonical.searchParams.delete(key);
        });
        nextURL = canonical.href;
        if (options.history !== 'none') {
          var state = { seamView: 'query' };
          if (options.history === 'replace') history.replaceState(state, '', nextURL);
          else history.pushState(state, '', nextURL);
        }
        currentViewURL = new URL(nextURL, location.href);
        // Land on the #anchor, as a page load would. A mutation always lands;
        // a GET of the view already shown (drawing it again in place) keeps
        // the owner's scroll, as a reload would.
        if (currentViewURL.hash && (mutation || currentViewURL.href !== shown)) {
          try {
            var anchor = document.getElementById(decodeURIComponent(currentViewURL.hash.slice(1)));
            if (anchor) anchor.scrollIntoView({ block: 'start' });
          } catch (e) {}
        }
        return true;
      });
    }).catch(function (error) {
      if (error && error.name === 'AbortError') return false;
      if (stale(error) && !mutation && !options.whole) {
        // patchPage has forgotten the held views, so this fetch is answered
        // whole.
        var whole = { whole: true };
        for (var key in options) {
          if (Object.prototype.hasOwnProperty.call(options, key)) whole[key] = options[key];
        }
        return load(rawURL, whole);
      }
      document.dispatchEvent(new CustomEvent('seam:content-error', { detail: { error: error } }));
      if (posted) {
        var undo = offered;
        outcome.undrawn = true;
        outcome.error = posted.searchParams.get('error') || '';
        flash((outcome.error || posted.searchParams.get('notice') || 'Saved.') + ' This page could not be refreshed.', outcome.error ? 'error' : 'ok', {
          label: 'Reload', run: function () {
            offered = undo;
            load(posted.href, { history: options.history, source: 'mutation', posted: posted });
          }
        });
        return true;
      }
      if (!outcome.error) outcome.error = 'Seamless did not answer.';
      flash('Could not update this view. The current data is unchanged.', 'error');
      return false;
    }).finally(function () {
      if (seq !== requestSeq) return;
      inflight = null;
      setBusy(false);
    });
  }

  function queryLink(anchor) {
    return anchor.hasAttribute('data-seam-query') || !!anchor.closest('[data-seam-query]');
  }

  document.addEventListener('click', function (event) {
    if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button === 1) return;
    var anchor = event.target.closest ? event.target.closest('a[href]') : null;
    if (!anchor || !queryLink(anchor) || anchor.target || anchor.hasAttribute('download')) return;
    var target;
    try { target = new URL(anchor.href, location.href); } catch (e) { return; }
    if (target.origin !== location.origin) return;
    if (target.pathname === location.pathname && target.search === location.search && target.hash) return;
    event.preventDefault();
    if (target.href === location.href) return;
    load(target.href, { history: 'push', source: 'query' });
  });

  document.addEventListener('submit', function (event) {
    var form = event.target;
    if (event.defaultPrevented || !form.matches) return;
    var submitter = event.submitter;
    var method = (submitter && submitter.hasAttribute('formmethod') ? submitter.formMethod : form.method || 'get').toLowerCase();
    var query = form.matches('form[data-seam-query]');
    var mutation = method === 'post' && !!form.closest('.main');
    if ((method === 'get' && !query) || (method !== 'get' && !mutation)) return;
    event.preventDefault();

    var action = submitter && submitter.hasAttribute('formaction') ? submitter.formAction : form.action || location.href;
    var target = new URL(action, location.href);
    var data;
    try { data = new FormData(form, submitter); }
    catch (e) {
      data = new FormData(form);
      if (submitter && submitter.name) data.append(submitter.name, submitter.value);
    }
    if (method === 'get') {
      target.search = '';
      data.forEach(function (value, key) {
        if (typeof value === 'string') target.searchParams.append(key, value);
      });
      load(target.href, { history: 'push', source: 'query' });
      return;
    }

    var body;
    if ((form.enctype || '').toLowerCase() === 'multipart/form-data') {
      body = data;
    } else {
      body = new URLSearchParams();
      data.forEach(function (value, key) {
        if (typeof value === 'string') body.append(key, value);
      });
    }
    // A form that saves at once (data-autosave, shell.js) changes no view:
    // its answer replaces the history entry instead of adding one per
    // switch. Every in-place POST ends with seam:submitted on the document:
    // the form, whether it landed with no error, and if not, why; undrawn
    // when the page could not be drawn after it, which the toast then says.
    var autosave = form.hasAttribute('data-autosave');
    var outcome = {};
    load(target.href, { method: 'POST', body: body, history: autosave ? 'replace' : 'push', source: 'mutation', outcome: outcome })
      .then(function (landed) {
        if (landed === null) return; // signed out: the page is leaving for the sign-in
        document.dispatchEvent(new CustomEvent('seam:submitted', {
          detail: { form: form, ok: landed === true && !outcome.error, error: outcome.error || '', undrawn: !!outcome.undrawn }
        }));
      });
  });

  document.addEventListener('change', function (event) {
    var form = event.target.closest ? event.target.closest('form[data-seam-query][data-seam-auto-submit]') : null;
    if (!form) return;
    if (typeof form.requestSubmit === 'function') form.requestSubmit();
  });

  // The reader's own addresses: its items under data-base, and data-rest,
  // where its pane at rest has an address outside that (Home's briefing).
  function inReader(path) {
    var reader = document.getElementById('lib-reader'), base = reader && reader.getAttribute('data-base');
    if (!base) return path === currentViewURL.pathname;
    return path === base || path.indexOf(base + '/') === 0 || path === reader.getAttribute('data-rest');
  }
  function needsView(rawURL) {
    var target = new URL(rawURL, location.href);
    if (target.origin !== location.origin || target.pathname.indexOf('/console/') !== 0) return false;
    return !inReader(target.pathname) || target.search !== currentViewURL.search;
  }

  window.addEventListener('popstate', function () {
    if (needsView(location.href)) load(location.href, { history: 'none', source: 'history' });
  });

  try {
    var initial = history.state || {};
    initial.seamView = initial.seamView || 'page';
    history.replaceState(initial, '', location.href);
  } catch (e) {}

  // The page as it arrived is the first thing the server said (see told).
  remember(document.querySelector('.main'));

  window.SeamConsole = {
    flash: flash,
    heldViews: heldViews,
    load: load,
    morph: morph,
    needsView: needsView,
    news: news,
    noticeBuild: noticeBuild,
    patchPage: patchPage,
    stale: stale,
    syncBadges: syncBadges,
    tell: tell,
    title: tabTitle,
    waiting: waitingNow,
    watch: watch
  };
})();
