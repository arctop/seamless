(function () {
  function flash(btn) {
    btn.classList.add('copied');
    btn.setAttribute('aria-label', 'Copied');
    setTimeout(function () { btn.classList.remove('copied'); btn.setAttribute('aria-label', 'Copy'); }, 1100);
  }
  function fallbackCopy(text) {
    var ta = document.createElement('textarea');
    ta.value = text; ta.setAttribute('readonly', ''); ta.style.position = 'fixed'; ta.style.top = '-1000px';
    document.body.appendChild(ta); ta.select();
    var ok = false;
    try { ok = document.execCommand('copy'); } catch (e) {}
    document.body.removeChild(ta);
    return ok;
  }
  document.addEventListener('click', function (e) {
    var btn = e.target.closest ? e.target.closest('.copy-btn[data-copy]') : null;
    if (!btn) return;
    e.preventDefault();
    var text = btn.getAttribute('data-copy');
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () { flash(btn); }, function () { if (fallbackCopy(text)) flash(btn); });
    } else if (fallbackCopy(text)) { flash(btn); }
  });

  function hintAt(el) { return el && el.closest ? el.closest('.hint') : null; }
  function hintOpen(h) {
    if (h.classList.contains('is-shut')) return false;
    return h.classList.contains('is-pinned') || h.matches(':hover') || h.contains(document.activeElement);
  }
  function shutHint(h) { h.classList.remove('is-pinned'); h.classList.add('is-shut'); }
  function shutOthers(except) {
    document.querySelectorAll('.hint').forEach(function (h) { if (h !== except && hintOpen(h)) shutHint(h); });
  }
  function placeHint(h) {
    var pop = h.querySelector('.hint-pop');
    if (!pop) return;
    pop.style.removeProperty('--hint-dx');
    var r = pop.getBoundingClientRect();
    if (!r.width) return;
    var edge = document.documentElement.clientWidth - 12;
    var dx = r.right > edge ? edge - r.right : (r.left < 12 ? 12 - r.left : 0);
    if (dx) pop.style.setProperty('--hint-dx', Math.round(dx) + 'px');
  }
  function enterHint(e) {
    var h = hintAt(e.target);
    if (!h || h.contains(e.relatedTarget)) return;
    h.classList.remove('is-shut');
    shutOthers(h);
    placeHint(h);
  }
  document.addEventListener('mouseover', enterHint);
  document.addEventListener('focusin', enterHint);
  document.addEventListener('mouseout', function (e) {
    var h = hintAt(e.target);
    if (h && !h.contains(e.relatedTarget) && !h.contains(document.activeElement)) h.classList.remove('is-shut');
  });
  document.addEventListener('focusout', function (e) {
    var h = hintAt(e.target);
    if (h && !h.contains(e.relatedTarget) && !h.matches(':hover')) h.classList.remove('is-shut');
  });
  document.addEventListener('click', function (e) {
    var btn = e.target.closest ? e.target.closest('.hint-btn') : null;
    var h = hintAt(btn);
    if (h) {
      e.preventDefault();
      if (h.classList.contains('is-pinned')) { shutHint(h); return; }
      shutOthers(h);
      h.classList.remove('is-shut');
      h.classList.add('is-pinned');
      placeHint(h);
      return;
    }
    if (hintAt(e.target)) return; // a tap on the tooltip itself keeps it
    document.querySelectorAll('.hint.is-pinned').forEach(function (p) { p.classList.remove('is-pinned'); });
  });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    document.querySelectorAll('.hint').forEach(function (h) { if (hintOpen(h)) shutHint(h); });
  });
})();
