window.SEAM_NO_LIVE_REFRESH = true; // preserve unsaved form state on this control surface
(function () {
  // Settings used to be one long page with anchors; a bookmark or an old link
  // may still carry one. Map it to its section, in place (the no-reload path).
  var legacy = { '#features': 'features', '#briefing-recipe': 'briefing', '#workspace-registry': 'workspaces', '#semantic-index': 'engine', '#runtime-profile': 'engine', '#settings-gardener': 'gardener' };
  // A hash maps only when the URL names no section, except the gardener's:
  // its switches left Knowledge engine, so their old link (s=engine with
  // #settings-gardener) opens Settings > Gardener on the block.
  var to = legacy[location.hash], at = /[?&]s=([^&#]*)/.exec(location.search);
  // This script runs while the page parses, before navigation.js (loaded at
  // the end of the body) defines SeamConsole, so the load waits for the
  // parsed document.
  function mapLegacy() {
    if (window.SeamConsole) window.SeamConsole.load('/console/settings?s=' + to + (to === 'gardener' ? location.hash : ''), { history: 'replace', source: 'query' });
  }
  if (to && (!at || (to === 'gardener' && at[1] === 'engine'))) {
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', mapLegacy, { once: true });
    else mapLegacy();
  }
})();
(function () {
  function snapshot(form) {
    return Array.from(new FormData(form).entries()).map(function (pair) { return pair[0] + '=' + pair[1]; }).sort().join('&');
  }
  function reflectDirty(form) {
    var state = document.getElementById(form._seamStateId);
    if (!state) return;
    var dirty = snapshot(form) !== form._seamBaseline;
    form.classList.toggle('is-dirty', dirty);
    state.querySelector('span:last-child').textContent = dirty ? form._seamDirtyText : form._seamCleanText;
  }
  // One snapshot-vs-now dirty tracker, shared by every editable Settings form.
  function enhanceDirtyForm(selector, stateId, dirtyText) {
    var form = document.querySelector(selector);
    var state = document.getElementById(stateId);
    if (!form || !state || !window.FormData) return;
    form._seamStateId = stateId;
    form._seamDirtyText = dirtyText;
    form._seamBaseline = snapshot(form);
    form._seamCleanText = state.querySelector('span:last-child').textContent;
    if (!form._seamWired) {
      form._seamWired = true;
      form.addEventListener('input', function () { reflectDirty(form); });
      form.addEventListener('change', function () { reflectDirty(form); });
    }
    reflectDirty(form);
  }
  // The Experience theme radios and the sidebar's toggle drive one per-browser
  // setting (layout.html's SeamTheme); each follows the other, and a morph
  // (which resets the radios to the unchecked server markup) re-syncs them.
  // The radios show the CHOICE -- System stays checked while the OS flips. It
  // is read from the attribute the pre-paint script set, not from SeamTheme:
  // this script runs before the layout's defines it.
  function syncThemeChoice() {
    var theme = document.documentElement.getAttribute('data-theme');
    var current = theme === 'dark' || theme === 'light' ? theme : 'system';
    document.querySelectorAll('[data-theme-choice] input[name="theme"]').forEach(function (input) {
      input.checked = input.value === current;
    });
  }
  document.addEventListener('change', function (event) {
    var input = event.target.closest ? event.target.closest('[data-theme-choice] input[name="theme"]') : null;
    if (input && window.SeamTheme) window.SeamTheme.set(input.value);
  });
  // On a phone the sub-nav is a scrolling row of chips: keep the open section's
  // chip in view, including one reached by URL from above the level.
  function revealActiveSection() {
    var chip = document.querySelector('.settings-subnav a.active');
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
  var row = revealActiveSection(), left = row ? row.scrollLeft : 0;
  if (row && document.fonts && document.fonts.ready) {
    document.fonts.ready.then(function () { if (row.isConnected && row.scrollLeft === left) revealActiveSection(); });
  }
  document.addEventListener('seam:content-updated', revealActiveSection);
  document.addEventListener('seam:theme', syncThemeChoice);
  document.addEventListener('seam:content-updated', syncThemeChoice);
  syncThemeChoice();
  // Discard puts a dirty form back to what the server rendered: the markup's
  // own default values are that baseline, so form.reset() is exact.
  document.addEventListener('click', function (event) {
    var discard = event.target.closest ? event.target.closest('[data-form-discard]') : null;
    if (!discard) return;
    var form = discard.closest('form');
    if (!form) return;
    form.reset();
    // As if edited back: the dirty tracker and the preset marker both follow.
    form.dispatchEvent(new Event('input', { bubbles: true }));
  });
  // Briefing presets: picking one fills the form (which still saves the whole
  // struct through its one route), and any edit re-marks the preset the values
  // now equal -- or none, which is Custom.
  function presetValues(radio) {
    try { return JSON.parse(radio.getAttribute('data-preset-values') || '{}'); } catch (e) { return {}; }
  }
  function formMatches(form, values) {
    return Object.keys(values).every(function (name) {
      var el = form.elements[name];
      if (!el) return false;
      if (el.type === 'checkbox') return el.checked === !!values[name];
      if (el.type === 'number') return el.value !== '' && Number(el.value) === Number(values[name]);
      return el.value === String(values[name]);
    });
  }
  function syncPresets() {
    var form = document.querySelector('[data-briefing-form]');
    var picker = document.querySelector('[data-brief-presets]');
    if (!form || !picker) return;
    var any = false;
    picker.querySelectorAll('input[name="briefing-preset"]').forEach(function (radio) {
      radio.checked = formMatches(form, presetValues(radio));
      if (radio.checked) any = true;
    });
    var custom = picker.querySelector('[data-preset-custom]');
    if (custom) custom.hidden = any;
  }
  document.addEventListener('change', function (event) {
    var radio = event.target.closest ? event.target.closest('input[name="briefing-preset"]') : null;
    var form = document.querySelector('[data-briefing-form]');
    if (!radio || !form) return;
    var values = presetValues(radio);
    Object.keys(values).forEach(function (name) {
      var el = form.elements[name];
      if (!el) return;
      if (el.type === 'checkbox') el.checked = !!values[name];
      else el.value = String(values[name]);
    });
    form.dispatchEvent(new Event('input', { bubbles: true }));
  });
  // A knob's unit slot says what a 0 means ("any age", "off") while the value
  // is 0, and its unit otherwise: the server draws it, and this follows every
  // edit, a preset pick and Discard. An empty field saves as 0, so it reads
  // as one.
  function syncKnobUnits() {
    document.querySelectorAll('[data-briefing-form] [data-knob-unit]').forEach(function (box) {
      var input = box.querySelector('input');
      var out = box.querySelector('input + span');
      if (!input || !out) return;
      var zero = Number(input.value) === 0;
      box.classList.toggle('is-zero', zero);
      out.textContent = box.getAttribute(zero ? 'data-zero' : 'data-unit');
    });
  }
  document.addEventListener('input', function (event) {
    if (event.target.closest && event.target.closest('[data-briefing-form]')) { syncPresets(); syncKnobUnits(); }
  });
  document.addEventListener('change', function (event) {
    if (event.target.closest && event.target.closest('[data-briefing-form]') && event.target.name !== 'briefing-preset') syncPresets();
  });
  document.addEventListener('seam:content-updated', syncPresets);
  document.addEventListener('seam:content-updated', syncKnobUnits);
  // Briefing preview: the form's CURRENT values -- saved or not -- and the
  // chosen project, assembled by the server and swapped into the panel body.
  // A preview is a read: nothing is saved, and no agent receives it. Edits are
  // debounced, and a newer request always wins over a slower older one.
  // When the page opens and when the project changes, the preview also prices
  // each preset for that project (presets=1), and the cards show the
  // estimates in place of the numbers that set them apart.
  var previewTimer = null;
  var previewSeq = 0;
  function showEstimates(body) {
    var list = body.querySelector('[data-preset-estimates]');
    if (!list) return;
    list.querySelectorAll('[data-preset]').forEach(function (item) {
      document.querySelectorAll('[data-preset-estimate]').forEach(function (slot) {
        if (slot.getAttribute('data-preset-estimate') !== item.getAttribute('data-preset')) return;
        slot.textContent = item.textContent;
        slot.classList.add('is-estimate');
      });
    });
  }
  function refreshPreview(withPresets) {
    var form = document.querySelector('[data-briefing-form]');
    var select = document.querySelector('[data-brief-preview-project]');
    var body = document.querySelector('[data-brief-preview-body]');
    if (!form || !select || !body || !window.FormData || !window.URLSearchParams) return;
    var params = new URLSearchParams(new FormData(form));
    params.set('project', select.value);
    if (withPresets === true) params.set('presets', '1');
    var seq = ++previewSeq;
    body.setAttribute('aria-busy', 'true');
    fetch('/console/settings/briefing/preview', {
      method: 'POST',
      body: params,
      credentials: 'same-origin',
      headers: { Accept: 'text/html' }
    }).then(function (response) {
      // A refused preview (invalid knobs, an unknown project) still answers
      // with a fragment: the same error flash the save would show.
      return response.text();
    }).then(function (html) {
      if (seq !== previewSeq) return;
      body.innerHTML = html;
      body.removeAttribute('aria-busy');
      showEstimates(body);
    }).catch(function () {
      if (seq !== previewSeq) return;
      body.removeAttribute('aria-busy');
      if (window.SeamConsole) window.SeamConsole.flash('Could not update the preview. Nothing was saved.', 'error');
    });
  }
  function schedulePreview() {
    if (previewTimer) clearTimeout(previewTimer);
    previewTimer = setTimeout(refreshPreview, 300);
  }
  document.addEventListener('input', function (event) {
    // A preset pick and Discard both announce themselves as an input event on
    // the form, so this one listener follows every way the values change.
    if (event.target.closest && event.target.closest('[data-briefing-form]') && !event.target.closest('[data-brief-preview]')) schedulePreview();
  });
  document.addEventListener('change', function (event) {
    if (event.target.closest && event.target.closest('[data-brief-preview-project]')) refreshPreview(true);
  });
  // A re-embed pass under way: the Stored vectors card follows it in place,
  // every two seconds while the tab is in sight, until the pass is done.
  // Only that card is morphed, so an unsaved form elsewhere keeps its values.
  // A failed fetch leaves the card as it is and tries again; a sign-in page
  // in its place (an expired cookie) stops it, for the next navigation to
  // handle.
  var reembedTimer = null;
  function followReembed() {
    if (reembedTimer || !document.querySelector('[data-vectors-card][data-reembed-running]')) return;
    reembedTimer = setTimeout(function () {
      reembedTimer = null;
      if (!document.querySelector('[data-vectors-card][data-reembed-running]') || !window.SeamConsole) return;
      if (document.hidden) { followReembed(); return; }
      fetch(location.href, {
        credentials: 'same-origin', cache: 'no-store',
        headers: { Accept: 'text/html', 'X-Seam-Partial': '1' }
      }).then(function (res) {
        if (new URL(res.url || location.href, location.href).pathname === '/console/login') return null;
        return res.ok ? res.text() : '';
      }).then(function (html) {
        if (html === null) return;
        var fresh = html ? new DOMParser().parseFromString(html, 'text/html').querySelector('[data-vectors-card]') : null;
        var card = document.querySelector('[data-vectors-card]');
        if (fresh && card) window.SeamConsole.morph(card, fresh);
        followReembed();
      }).catch(function () { followReembed(); });
    }, 2000);
  }
  function enhanceSettings() {
    followReembed();
    enhanceDirtyForm('[data-briefing-form]', 'brief-state', 'Unsaved changes: save to use them for new sessions.');
    enhanceDirtyForm('[data-backups-form]', 'backups-state', 'Unsaved changes: save to use them from the next backup.');
    refreshPreview(true);
  }
  enhanceSettings();
  document.addEventListener('seam:content-updated', enhanceSettings);
  // Settings > Workspaces: the directory's filter and its With repo routes
  // switch narrow the rows in the page, with no reload. The filter matches a
  // row's slug, name and repo routes (data-workspace-find); the switch keeps
  // the rows that have a route. The server draws every row and keeps the bar
  // hidden, so without script nothing is hidden; this reveals the bar and
  // applies both, on load and after every in-place swap. The listeners sit on
  // document, so a section swapped in needs no wiring, and the bar is
  // data-live-skip, so a redraw keeps what the owner typed and switched.
  function filterWorkspaces() {
    var panel = document.querySelector('[data-workspace-directory]');
    if (!panel) return;
    var tools = panel.querySelector('[data-workspace-tools]');
    if (tools) tools.hidden = false;
    var filter = panel.querySelector('[data-workspace-filter]');
    var routedOnly = panel.querySelector('[data-workspace-routed-only]');
    var query = filter ? filter.value.trim().toLowerCase() : '';
    var onlyRouted = !!(routedOnly && routedOnly.checked);
    var rows = panel.querySelectorAll('[data-workspace-find]');
    var shown = 0;
    var unrouted = 0;
    rows.forEach(function (row) {
      var match = query === '' || row.getAttribute('data-workspace-find').toLowerCase().indexOf(query) !== -1;
      var keep = match && (!onlyRouted || row.hasAttribute('data-workspace-routed'));
      if (match && !keep) unrouted++;
      row.hidden = !keep;
      if (keep) shown++;
    });
    var count = panel.querySelector('[data-workspace-shown]');
    if (count) count.textContent = shown === rows.length ? String(rows.length) : shown + ' of ' + rows.length;
    var none = panel.querySelector('[data-workspace-none]');
    if (none) {
      none.hidden = shown > 0 || rows.length === 0;
      none.textContent = unrouted > 0
        ? 'No project with a repo route matches. ' + unrouted + ' without one ' + (unrouted === 1 ? 'does.' : 'do.')
        : 'No project matches.';
    }
  }
  document.addEventListener('input', function (event) {
    if (event.target.matches && event.target.matches('[data-workspace-filter]')) filterWorkspaces();
  });
  document.addEventListener('change', function (event) {
    if (event.target.matches && event.target.matches('[data-workspace-routed-only]')) filterWorkspaces();
  });
  document.addEventListener('seam:content-updated', filterWorkspaces);
  filterWorkspaces();
})();
(function () {
  // Settings > Updates follows an update in place. This page turns the
  // general live refresh off (above), so the section draws itself again: on
  // an update.* event, once the stream is open again after the daemon's
  // restart (seam:stream-resumed), and every few seconds while it shows an
  // update under way (data-update-applying) -- never over a form with unsaved
  // changes. A redraw the new build answers announces it (navigation.js), and
  // the page then reloads itself once that is safe (layout.html). While
  // Seamless restarts a fetch fails; that is expected, and quiet.
  var timer = null;
  function section() { return document.getElementById('updates'); }
  function applying() { return !!document.querySelector('#updates [data-update-applying]'); }
  function redraw() {
    if (!window.SeamConsole || !window.SeamConsole.patchPage) return Promise.resolve(false);
    return fetch(location.href, {
      credentials: 'same-origin', cache: 'no-store',
      headers: { Accept: 'text/html', 'X-Seam-Partial': '1' }
    }).then(function (res) {
      var final = new URL(res.url || location.href, location.href);
      if (final.pathname === '/console/login') { location.assign(final.href); return false; }
      if (!res.ok) return false;
      return res.text().then(function (html) {
        var doc = new DOMParser().parseFromString(html, 'text/html');
        if (!doc.getElementById('updates')) return false;
        return window.SeamConsole.patchPage(doc, 'updates', res.headers.get('X-Seam-Build'));
      });
    }).catch(function () { return false; });
  }
  function schedule(delay) {
    if (timer) clearTimeout(timer);
    timer = setTimeout(function () {
      timer = null;
      if (!section()) return;
      if (document.hidden || document.querySelector('.settings-page form.is-dirty')) { schedule(2000); return; }
      redraw().then(function () { if (section() && applying() && !timer) schedule(3000); });
    }, delay);
  }
  function follow() { if (section() && applying() && !timer) schedule(3000); }
  document.addEventListener('seam:event', function (e) {
    var kind = e.detail && e.detail.kind;
    if (typeof kind === 'string' && kind.indexOf('update.') === 0 && section()) schedule(600);
  });
  document.addEventListener('seam:stream-resumed', function () { if (section()) schedule(600); });
  document.addEventListener('seam:content-updated', follow);
  follow();
})();
