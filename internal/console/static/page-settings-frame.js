SeamConsole.page('page-settings-frame.js', function (main, life) {
  // On a phone the list of sections is a scrolling row of chips: keep the open
  // section's chip in view, including one reached by URL from above the level.
  function reveal() {
    var chip = main.querySelector('.settings-subnav a.active');
    var nav = chip && chip.parentElement;
    if (!nav || nav.scrollWidth <= nav.clientWidth) return null;
    // Rects, not offsetLeft: the phone row is position: static, so a chip's
    // offsetParent is some ancestor rather than the row it scrolls in.
    var gap = chip.getBoundingClientRect().left - nav.getBoundingClientRect().left;
    nav.scrollLeft = Math.max(0, nav.scrollLeft + gap - (nav.clientWidth - chip.offsetWidth) / 2);
    return nav;
  }
  // The chips grow when the typeface arrives, after this script runs: center
  // the open one again then, unless the owner has moved the row meanwhile.
  var row = reveal(), left = row ? row.scrollLeft : 0;
  if (row && document.fonts && document.fonts.ready) {
    document.fonts.ready.then(function () { if (life.live() && row.isConnected && row.scrollLeft === left) reveal(); });
  }
  life.on(document, 'seam:content-updated', reveal);
});
