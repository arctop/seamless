/* Review holds a review in progress: no live refresh, no build reload.
   One function, for the instant shell. */
(function () {
  'use strict';
  window.SEAM_NO_LIVE_REFRESH = true;
  window.SEAM_NO_BUILD_RELOAD = true;
})();
