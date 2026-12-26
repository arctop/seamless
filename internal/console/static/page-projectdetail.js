/* The tab bar's keys. Its tabs are links, so Tab and Enter already work;
     a tablist also moves between its tabs with Left and Right (Home and End
     for the ends), and opens the one in focus with Space. Focus moves alone:
     a tab is opened by Enter, Space or a click, never by walking past it,
     since opening one fetches it. Delegated, so a morph changes nothing. */
SeamConsole.page('page-projectdetail.js', function (main, life) {
  life.on(document, 'keydown', function (e) {
    var tab = e.target.closest ? e.target.closest('#tabs [role="tab"]') : null;
    if (!tab || e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;
    var tabs = Array.prototype.slice.call(tab.parentNode.querySelectorAll('[role="tab"]'));
    var at = tabs.indexOf(tab), to = null;
    if (e.key === ' ') { e.preventDefault(); tab.click(); return; }
    if (e.key === 'ArrowRight') to = tabs[(at + 1) % tabs.length];
    else if (e.key === 'ArrowLeft') to = tabs[(at + tabs.length - 1) % tabs.length];
    else if (e.key === 'Home') to = tabs[0];
    else if (e.key === 'End') to = tabs[tabs.length - 1];
    if (!to) return;
    e.preventDefault();
    to.focus();
  });
});
SeamConsole.page('page-projectdetail.js', function (main, life) {
  /* Interactions tab: the shared IX module auto-formats the server-rendered
     request/response bodies (enhance) on load and after each in-place morph;
     here we draw the project's volume histogram and wire the category filter,
     reusing the shared IX helpers so it matches the live feed. The panel is
     on the page only while its tab is open, and a tab switch brings it in
     place, so this mounts each panel it finds once: on load and after every
     morph (seam:content-updated). */
  if (!window.IX) return;
  function mount() {
    var feed = document.getElementById('ix-pfeed');
    var kinds = document.getElementById('ix-pkinds');
    if (!feed || feed.seamIxMounted) return;
    feed.seamIxMounted = true;
    window.IX.mountVolume(document.getElementById('ix-pvol'), feed, kinds);
    window.IX.wireKindFilter(kinds, feed);
  }
  mount();
  life.on(document, 'seam:content-updated', mount);
});
