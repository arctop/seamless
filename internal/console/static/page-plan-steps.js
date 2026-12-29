SeamConsole.page('page-plan-steps.js', function (main, life) {
  /* Plan cards' steps, on a project's Plans & tasks panel and on Plans (the
     board and a plan's page, each a [data-plan-scope]). Step rows are
     <details>; opening one fetches the task's peek fragment into its dossier
     once and the client owns it from then on (the container is
     data-live-skip, so a live morph leaves it alone). A plan is one card
     whose fold opens its steps (.plan-card > details.plan-fold): a card
     that leaves them out of the page fetches them the same way the first
     time its fold is open, and so does a long run of closed steps
     (details.step-run). Every listener is delegated from the document and
     every lookup is re-queried, so a morph that replaces panel nodes cannot
     leave a stale handle behind. Nothing here navigates: a failed fetch
     writes an error line into the box and the visible data stays exactly as
     it was. */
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
  life.on(document, 'toggle', function (e) {
    var row = e.target;
    if (!row.matches || !row.matches('details.step') || !row.open || !inPanel(row)) return;
    var box = row.querySelector('.step-dossier');
    if (box && !box.getAttribute('data-loaded')) fill(box);
  }, true);

  // A fold whose rows are not in the page (a card's steps, a long run of
  // closed ones): they are fetched the first time the fold is open, into a
  // box the client owns from then on. The box is the fold's own, never one
  // of a fold inside it.
  function boxOf(fold) {
    var boxes = fold.querySelectorAll('[data-plan-steps]');
    for (var i = 0; i < boxes.length; i++) {
      if (boxes[i].closest('details') === fold) return boxes[i];
    }
    return null;
  }
  function loadSteps(fold) {
    var box = boxOf(fold);
    if (!box || box.getAttribute('data-loaded')) return;
    box.setAttribute('data-loaded', 'loading');
    // What the opened plan's own actions return to: the page that shows it.
    var scope = scopeOf(box);
    var back = scope ? scope.getAttribute('data-return') : '';
    var url = box.getAttribute('data-plan-steps') + (back ? '&next=' + encodeURIComponent(back) : '');
    fetch(url, { credentials: 'same-origin', headers: { Accept: 'text/html' } })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); })
      .then(function (html) {
        box.classList.remove('dossier-error');
        box.innerHTML = html;
        box.setAttribute('data-loaded', '1');
        toStep();
      })
      .catch(function () {
        box.textContent = 'Could not load the plan. Nothing changed.';
        box.classList.add('dossier-error');
        box.removeAttribute('data-loaded'); // a later open retries
      });
  }
  // An opened card takes a row of its own and a closed one goes back to its
  // place: either way its fold stays under the pointer that pressed it, and
  // the other cards move around it.
  var pressed = null;
  life.on(document, 'click', function (e) {
    var sum = e.target.closest ? e.target.closest('.wk-grid .plan-fold > summary') : null;
    pressed = sum && { fold: sum.parentNode, top: sum.getBoundingClientRect().top };
  }, true);
  life.on(document, 'toggle', function (e) {
    var fold = e.target;
    if (!fold.matches || !fold.matches('details.plan-fold, details.step-run') || !inPanel(fold)) return;
    if (pressed && pressed.fold === fold) {
      var moved = fold.firstElementChild.getBoundingClientRect().top - pressed.top;
      if (Math.abs(moved) > 1) window.scrollBy(0, moved);
    }
    pressed = null;
    if (fold.open) loadSteps(fold);
  }, true);
  // The plan the address names starts open: its line, or the line a row the
  // address names is in. A fold the server drew open loads its steps too.
  function openNamed() {
    var id = '';
    try { id = decodeURIComponent((location.hash || '').replace(/^#/, '')); } catch (e) { id = ''; }
    var at = id ? document.getElementById(id) : null;
    var card = at && at.closest ? at.closest('.plan-card') : null;
    var fold = card && inPanel(card) ? card.querySelector('details.plan-fold') : null;
    if (fold && !fold.open) fold.open = true;
    document.querySelectorAll('details.plan-fold[open], details.step-run[open]').forEach(function (f) { if (inPanel(f)) loadSteps(f); });
  }
  // A star, an approval or a suggestion decided inside an opened plan morphs
  // the page around its box, which the morph skips: fetch that box again
  // once the update has landed.
  var staleFold = '';
  life.on(document, 'submit', function (e) {
    var box = e.target.closest ? e.target.closest('.plan-lazy-box') : null;
    if (box && inPanel(box) && !e.target.closest('.step-dossier')) staleFold = box.id;
  }, true);
  life.on(window, 'hashchange', openNamed);
  life.on(document, 'seam:content-updated', function () {
    var box = staleFold ? document.getElementById(staleFold) : null;
    staleFold = '';
    if (box) box.removeAttribute('data-loaded');
    openNamed();
  });
  openNamed();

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
    // A step that asks the owner something is reached to be answered: its
    // Answer opens with it.
    var ask = answerOf(target);
    if (ask) ask.open = true;
  }
  // The folded answer of a row: a step's stands in the block after it, a
  // list row's inside it.
  function answerOf(row) {
    if (!row || !row.matches) return null;
    if (row.matches('details.step')) {
      var gate = row.nextElementSibling;
      return gate && gate.matches('.work-gate') ? gate.querySelector('details.work-answer') : null;
    }
    return row.querySelector('details.work-answer');
  }
  life.on(document, 'click', function (e) {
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
  life.on(document, 'click', function (e) {
    var open = e.target.closest ? e.target.closest('[data-open-step]') : null;
    if (!open || !inPanel(open) || e.metaKey || e.ctrlKey || e.shiftKey || e.button === 1) return;
    var row = document.getElementById(open.getAttribute('data-open-step'));
    if (!row || row.tagName !== 'DETAILS') return;
    e.preventDefault();
    row.open = true;
    reveal(row);
  });
  life.on(document, 'animationend', function (e) {
    if (e.target.classList && e.target.classList.contains('flash')) e.target.classList.remove('flash');
  });

  // Lease countdown. One interval, re-querying every tick so a morph that
  // replaced the rows is picked up without any cached node going stale.
  life.every(function () {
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
  life.on(document, 'submit', function (e) {
    var box = e.target.closest ? e.target.closest('.step-dossier') : null;
    if (box && inPanel(box)) stale = box.id;
  }, true);
  life.on(document, 'seam:content-updated', function () {
    if (!stale) return;
    var box = document.getElementById(stale);
    stale = '';
    if (!box) return;
    box.removeAttribute('data-loaded');
    fill(box);
  });

  // a on a row whose question waits behind Answer opens the fold and puts
  // the caret in its field: the row's own decision key (rows.js) finds no
  // button while the fold hides it, so the key comes here. Enter answers.
  function foldedAnswer() {
    var el = window.SeamKeys.at();
    var row = el && el.closest ? el.closest('[data-row]') : null;
    if (!row || !inPanel(row) && !row.closest('[data-ml-list]')) return null;
    var ask = answerOf(row);
    return ask && !ask.open ? ask : null;
  }
  life.key({
    key: 'a', group: 'Rows', label: 'Answer the row\u2019s question: opens its field',
    page: function () { return !!document.querySelector('.main details.work-answer'); },
    when: function () { return !!foldedAnswer(); },
    run: function () {
      var ask = foldedAnswer();
      ask.open = true;
      var field = ask.querySelector('input[name="note"]');
      if (field) field.focus();
    }
  });
  // Right on a step a shut card names (wk-now-row) opens the card at that
  // step: rows.js finds no row to go into from such a line, so the key comes
  // here. The card takes the focus, and gives it to the step once the step
  // is drawn (fetched steps call toStep), unless the focus moved on.
  var follow = null;
  function namedStep() {
    var el = window.SeamKeys.at();
    var line = el && el.closest ? el.closest('.wk-now-row') : null;
    var card = line && inPanel(line) ? line.closest('.plan-card') : null;
    return card && card.querySelector('details.plan-fold:not([open])') ? line : null;
  }
  function toStep() {
    var f = follow, step = f && document.getElementById(f.id), at = document.activeElement;
    if (!step || !f.card.contains(step)) return;
    follow = null;
    var to = window.SeamRows.target(step);
    if ((at !== f.card && at !== document.body) || !to.getClientRects().length) return;
    to.focus({ preventScroll: true });
    to.scrollIntoView({ block: 'nearest' });
  }
  life.key({
    key: 'ArrowRight', group: 'Rows', label: 'From a step a plan card names: open the card at that step', palette: false,
    page: function () { return !!document.querySelector('.main .plan-card .wk-now-row'); },
    when: function () { return !!namedStep(); },
    run: function () {
      var line = namedStep(), card = line.closest('.plan-card');
      follow = { card: card, id: line.id.slice(4) };
      card.focus({ preventScroll: true });
      card.querySelector('details.plan-fold').open = true;
      toStep();
    }
  });
  // Opened by hand, the fold gives its field the caret too.
  life.on(document, 'toggle', function (e) {
    var ask = e.target;
    if (!ask.matches || !ask.matches('details.work-answer') || !ask.open) return;
    var field = ask.querySelector('input[name="note"]');
    if (field && document.activeElement && ask.contains(document.activeElement)) field.focus();
  }, true);

  // The chain a step stands in: while the pointer or the focus is on a row,
  // the rows it waits on and the rows that wait on it are lit (data-deps, on
  // the row's mark, names its unfinished blockers). Only rows drawn in the
  // same card.
  var lit = [];
  function depsOf(row) {
    var dot = row.querySelector('summary > .wk-dot[data-deps]');
    return dot ? dot.getAttribute('data-deps').split(' ') : [];
  }
  function unlight() {
    lit.forEach(function (el) { el.classList.remove('is-before', 'is-after'); });
    lit = [];
  }
  function light(row) {
    unlight();
    var card = row.closest('.plan-card');
    if (!card) return;
    var deps = depsOf(row);
    card.querySelectorAll('details.step').forEach(function (other) {
      if (other === row || !other.id) return;
      var mark = '';
      if (deps.indexOf(other.id) >= 0) mark = 'is-before';
      else if (depsOf(other).indexOf(row.id) >= 0) mark = 'is-after';
      if (!mark) return;
      other.classList.add(mark);
      lit.push(other);
    });
  }
  var litFor = null;
  function chainAt(e) {
    var row = e.target.closest ? e.target.closest('details.step') : null;
    if (row && !inPanel(row)) row = null;
    if (row === litFor) return;
    litFor = row;
    if (row) light(row); else unlight();
  }
  life.on(document, 'mouseover', chainAt);
  life.on(document, 'focusin', chainAt);
  life.on(document, 'seam:content-updated', function () { litFor = null; unlight(); });
});
