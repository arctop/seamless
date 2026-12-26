SeamConsole.page('page-projects.js', function (main, life) {
  /* The board remembers the owner's view and sort in this browser. A URL that
     names a view or a sort wins, and is what gets remembered; one that names
     neither shows the remembered pair, drawn in place by the shared no-reload
     path (navigation.js), never a reload. The page names what it shows in its
     data-board-* attributes, which every morph keeps current, so this runs
     again after each in-place load. Storage can be off (a private window):
     then the server's default stands, as it does for a kept sort this level
     does not offer (Basic has no Reach). */
  var KEYS = { group: 'seamless-projects-view', sort: 'seamless-projects-sort' };
  var VALID = { group: ['activity', 'family', 'flat'], sort: ['recent', 'coverage', 'name', 'favorites'] };
  function read(key) { try { return localStorage.getItem(key); } catch (e) { return null; } }
  function write(key, value) { try { localStorage.setItem(key, value); } catch (e) {} }
  function board() { return document.querySelector('.main [data-ops="projects"]'); }
  function remember() {
    var page = board();
    if (!page) return;
    var params = new URLSearchParams(location.search);
    ['group', 'sort'].forEach(function (p) {
      var shown = page.getAttribute('data-board-' + p);
      if (params.has(p) && VALID[p].indexOf(shown) >= 0) write(KEYS[p], shown);
    });
  }
  function restore() {
    var page = board();
    if (!page || !window.SeamConsole) return;
    var url = new URL(location.href);
    var changed = false;
    ['group', 'sort'].forEach(function (p) {
      if (url.searchParams.has(p)) return;
      var kept = read(KEYS[p]);
      if (kept && VALID[p].indexOf(kept) >= 0 && kept !== page.getAttribute('data-board-' + p) && page.querySelector('a[href*="' + p + '=' + kept + '&"]')) {
        url.searchParams.set(p, kept);
        changed = true;
      }
    });
    if (changed) window.SeamConsole.load(url.href, { history: 'replace', source: 'query' });
  }
  remember();
  restore();
  /* An in-place load names its URL just after the morph that announces it. */
  life.on(document, 'seam:content-updated', function () { life.after(remember, 0); });
});
