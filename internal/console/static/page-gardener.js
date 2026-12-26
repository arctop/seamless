/* Review holds a review in progress: no live refresh, no build reload. */
SeamConsole.page('page-gardener.js', function (main, life) {
  life.set('SEAM_NO_LIVE_REFRESH', true);
  life.set('SEAM_NO_BUILD_RELOAD', true);
});
