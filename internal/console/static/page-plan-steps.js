(function () {
  /* Plan cards' steps, on a project's Plans & tasks panel and on Plans (the
     board and a plan's page, each a [data-plan-scope]). Step rows are
     <details>; opening one fetches the task's peek fragment into its dossier
     once and the client owns it from then on (the container is
     data-live-skip, so a live morph leaves it alone). A board card that is not
     open with its steps (details.plan-lazy) fetches them the same way when
     opened. Every listener is delegated from the document and every lookup is
     re-queried, so a morph that replaces panel nodes cannot leave a stale
     handle behind. Nothing here navigates: a failed fetch writes an error line
     into the box and the visible data stays exactly as it was. */
  var PANEL = '.tabpanel[data-panel="tasks"], [data-plan-scope]';
  function scopeOf(el) { return el && el.closest ? el.closest(PANEL) : null; }
  function inPanel(el) { return !!scopeOf(el); }

  function fill(box) {
    var src = box.getAttribute('data-dossier');
    if (!src) return;
    box.setAttribute('data-loaded', 'loading');
    // The reader's actions return to this row: the page's own URL (a
    // scope's data-return; the project tab's Plans & tasks), at the row.
    var scope = scopeOf(box);
    var row = box.closest('details.step');
    var back = (scope && scope.getAttribute('data-return')) || (location.pathname + '?tab=tasks');
    var url = src + '?peek=1&next=' + encodeURIComponent(back + (row && row.id ? '#' + row.id : ''));
    fetch(url, { credentials: 'same-origin', headers: { Accept: 'text/html' } })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); })
      .then(function (html) {
        box.classList.remove('dossier-error');
        box.innerHTML = html;
        // The task's own page, as a page: the read-in-place panel leaves a
        // data-no-panel link to navigate (the dossier already reads it here).
        var open = document.createElement('a');
        open.className = 'dossier-open';
        open.href = src;
        open.setAttribute('data-no-panel', '');
        open.textContent = 'open full ↗';
        box.appendChild(open);
        box.setAttribute('data-loaded', '1');
      })
      .catch(function () {
        box.textContent = 'Could not load this task. The row is unchanged.';
        box.classList.add('dossier-error');
        box.removeAttribute('data-loaded'); // a later open retries
      });
  }

  // `toggle` does not bubble, so this delegation listens in the capture phase.
  document.addEventListener('toggle', function (e) {
    var row = e.target;
    if (!row.matches || !row.matches('details.step') || !row.open || !inPanel(row)) return;
    var box = row.querySelector('.step-dossier');
    if (box && !box.getAttribute('data-loaded')) fill(box);
  }, true);

  // A board card's steps, loaded the first time it is opened.
  document.addEventListener('toggle', function (e) {
    var lazy = e.target;
    if (!lazy.matches || !lazy.matches('details.plan-lazy') || !lazy.open || !inPanel(lazy)) return;
    var box = lazy.querySelector('[data-plan-steps]');
    if (!box || box.getAttribute('data-loaded')) return;
    box.setAttribute('data-loaded', 'loading');
    fetch(box.getAttribute('data-plan-steps'), { credentials: 'same-origin', headers: { Accept: 'text/html' } })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); })
      .then(function (html) {
        box.classList.remove('dossier-error');
        box.innerHTML = html;
        box.setAttribute('data-loaded', '1');
      })
      .catch(function () {
        box.textContent = 'Could not load the steps. The card is unchanged.';
        box.classList.add('dossier-error');
        box.removeAttribute('data-loaded'); // a later open retries
      });
  }, true);

  // Chain / ledger chips scroll to their step instead of navigating. Blockers
  // are always live rows, but a ledger entry can point into a folded done run,
  // so open every <details> above the target first.
  function reveal(target) {
    for (var p = target.parentElement; p; p = p.parentElement) {
      if (p.tagName === 'DETAILS') p.open = true;
      if (p.matches && p.matches(PANEL)) break;
    }
    target.scrollIntoView({ behavior: 'smooth', block: 'center' });
    target.classList.remove('flash');
    void target.offsetWidth;
    target.classList.add('flash');
  }
  document.addEventListener('click', function (e) {
    var chip = e.target.closest ? e.target.closest('[data-jump]') : null;
    if (!chip || !inPanel(chip) || e.metaKey || e.ctrlKey || e.shiftKey || e.button === 1) return;
    e.preventDefault(); // also stops the click from toggling the row it sits in
    var id = (chip.getAttribute('href') || '').replace(/^#/, '');
    var target = id ? document.getElementById(id) : null;
    if (target) reveal(target);
  });

  // A claimless step's strip opens the step's own row, whose dossier is the
  // task's peek (the toggle listener above loads it). Without script the link
  // opens the task's page.
  document.addEventListener('click', function (e) {
    var open = e.target.closest ? e.target.closest('[data-open-step]') : null;
    if (!open || !inPanel(open) || e.metaKey || e.ctrlKey || e.shiftKey || e.button === 1) return;
    var row = document.getElementById(open.getAttribute('data-open-step'));
    if (!row || row.tagName !== 'DETAILS') return;
    e.preventDefault();
    row.open = true;
    reveal(row);
  });
  document.addEventListener('animationend', function (e) {
    if (e.target.classList && e.target.classList.contains('flash')) e.target.classList.remove('flash');
  });

  // Lease countdown. One interval, re-querying every tick so a morph that
  // replaced the rows is picked up without any cached node going stale.
  setInterval(function () {
    var now = Date.now();
    document.querySelectorAll('[data-lease-exp]').forEach(function (el) {
      if (!inPanel(el)) return;
      var exp = Date.parse(el.getAttribute('data-lease-exp'));
      var v = el.querySelector('.v');
      if (isNaN(exp) || !v) return;
      var left = Math.floor((exp - now) / 1000);
      if (left <= 0) {
        var gone = Math.floor(-left / 60);
        var ago = gone < 1 ? 'lapsed just now' : gone < 60 ? 'lapsed ' + gone + 'm ago' :
          gone < 1440 ? 'lapsed ' + Math.floor(gone / 60) + 'h ago' : 'lapsed ' + Math.floor(gone / 1440) + 'd ago';
        if (v.textContent !== ago) v.textContent = ago;
        el.classList.add('lease-lapsed');
        el.classList.remove('lease-warn');
        return;
      }
      // Words, as every other lease in the console reads (render.go
      // leaseLeft): "42m left", never "42:07", which reads as a clock time.
      // Written only when it changes: the same words set again repaint the row.
      var words = left >= 3600 ? Math.floor(left / 3600) + 'h ' + Math.floor((left % 3600) / 60) + 'm left' :
        left < 60 ? '<1m left' : Math.floor(left / 60) + 'm left';
      if (v.textContent !== words) v.textContent = words;
      el.classList.remove('lease-lapsed');
      el.classList.toggle('lease-warn', left < 300);
    });
  }, 1000);

  // A star or release posted from inside a dossier morphs the page around it,
  // but the dossier itself is skipped by the morph -- so refetch that one
  // fragment after the update lands, or it would keep showing the old state.
  var stale = '';
  document.addEventListener('submit', function (e) {
    var box = e.target.closest ? e.target.closest('.step-dossier') : null;
    if (box && inPanel(box)) stale = box.id;
  }, true);
  document.addEventListener('seam:content-updated', function () {
    if (!stale) return;
    var box = document.getElementById(stale);
    stale = '';
    if (!box) return;
    box.removeAttribute('data-loaded');
    fill(box);
  });
})();
