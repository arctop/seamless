/* A new build. navigation.js compares every page, patch and live stream the
   daemon answers with the build this page loaded (the seamless-build meta,
   static.go), and announces another one once (seam:build-changed). This
   document still runs the old build's stylesheet and scripts, which may not
   match the markup the new build draws, so it loads itself again: the one
   reload the console makes on its own, beside a sign-in
   (console-data-updates-never-reload-document).

   It waits for the first moment nothing is in progress -- no text being
   typed or left unsent, no file chosen, no Settings form with unsaved
   changes, no selection, no reading panel, detail pane or palette open, no
   request in flight, no confirm armed, no Undo on offer, no passkey ceremony
   -- and reloads at most once per build: a reload that lands on the old
   build again (sessionStorage remembers the build it went for, and without
   storage it never reloads) leaves the build notice up instead of trying
   again. Until then the notice's Reload (layout.html) is the owner's. A page
   whose state a reload would lose even while idle (a ceremony, a code on
   screen, a review under way) sets window.SEAM_NO_BUILD_RELOAD and keeps
   the notice alone. */
(function () {
  'use strict';

  var KEY = 'seam:reloaded-for';
  var WAIT_MS = 1500;
  var TEXT = { text: 1, search: 1, url: 1, email: 1, tel: 1, password: 1, number: 1 };
  var want = '';
  var timer = null;

  function textField(el) {
    if (!el || !el.matches) return false;
    if (el.isContentEditable || el.tagName === 'TEXTAREA') return true;
    return el.tagName === 'INPUT' && !!TEXT[el.type];
  }

  // typed: text entered and not sent, a file chosen and not uploaded, or a
  // Settings form with unsaved changes (its dirty tracker). A field out of
  // sight (the closed palette's) does not count.
  function typed() {
    if (document.querySelector('form.is-dirty')) return true;
    var fields = document.querySelectorAll('input, textarea');
    for (var i = 0; i < fields.length; i++) {
      var f = fields[i];
      if (f.disabled || f.readOnly || f.closest('[hidden]')) continue;
      if (f.type === 'file') {
        if (f.files && f.files.length) return true;
        continue;
      }
      if (textField(f) && f.value !== f.defaultValue) return true;
    }
    return false;
  }

  function busy() {
    if (textField(document.activeElement)) return true;
    var s = window.getSelection && window.getSelection();
    if (s && s.type === 'Range' && String(s).trim()) return true;
    if (window.SeamPanel && window.SeamPanel.isOpen && window.SeamPanel.isOpen()) return true;
    if (window.SeamPasskey && window.SeamPasskey.busy && window.SeamPasskey.busy()) return true;
    var palette = document.getElementById('cmdk');
    if (palette && !palette.hidden) return true;
    // A request in flight, a confirm armed, an Undo on offer, a detail pane open.
    if (document.querySelector('.main[aria-busy="true"], button[data-armed], #live-toast:not([hidden]) button, .list-detail-split.detail-open')) return true;
    return typed();
  }

  function tried(build) {
    try { return sessionStorage.getItem(KEY) === build; } catch (e) { return true; }
  }

  function attempt() {
    timer = null;
    if (!want || window.SEAM_NO_BUILD_RELOAD) return;
    if (busy()) { timer = setTimeout(attempt, WAIT_MS); return; }
    try { sessionStorage.setItem(KEY, want); } catch (e) { return; }
    location.reload();
  }

  document.addEventListener('seam:build-changed', function (e) {
    var build = e.detail && e.detail.build;
    if (!build || tried(build)) return;
    want = build;
    if (timer) clearTimeout(timer);
    attempt();
  });
})();
