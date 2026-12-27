/* Review holds a review in progress: no live refresh, no build reload. A
   decision that lands redraws the page with its notice, and the head's count
   drops into place (screen-review.css, rv-moved): the rule plays when the
   count is drawn, and this plays it again where the redraw kept the node. */
SeamConsole.page('page-gardener.js', function (main, life) {
  life.set('SEAM_NO_LIVE_REFRESH', true);
  life.set('SEAM_NO_BUILD_RELOAD', true);
  var moved = main.querySelector('.rv-bar .mv2-count[data-moved]');
  if (!moved) return;
  moved.removeAttribute('data-moved');
  life.frame(function () { moved.setAttribute('data-moved', ''); });
});
