(function () {
  // A release under peer_auth: one passkey over the preview hash. Begin and
  // finish post the change's fields with the hash; the daemon recomputes the
  // preview each time and refuses a hash that moved.
  var pk = window.SeamPasskey;
  function enhance() {
    var form = document.getElementById('fam-passkey');
    if (!form || form._seamWired || !pk) return;
    form._seamWired = true;
    // A refresh must not redraw the form under a ceremony; a new build's
    // reload already waits for one (passkey.js busy, build.js).
    window.SEAM_NO_LIVE_REFRESH = true;
    var status = document.getElementById('fam-status');
    var go = document.getElementById('fam-passkey-go');
    function say(msg) { if (status) status.textContent = msg; }
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (!pk.supported()) { say('This browser cannot use a passkey here.'); return; }
      var fields = {};
      new FormData(form).forEach(function (v, k) {
        if (fields[k] === undefined) fields[k] = v; else fields[k] = [].concat(fields[k], v);
      });
      var params = function (extra) {
        var p = new URLSearchParams();
        Object.keys(fields).forEach(function (k) { [].concat(fields[k]).forEach(function (v) { p.append(k, v); }); });
        Object.keys(extra || {}).forEach(function (k) { p.append(k, extra[k]); });
        return p;
      };
      go.disabled = true;
      say('Follow your browser\'s prompt.');
      var id = '';
      pk.post(form.getAttribute('data-passkey-begin'), params()).then(function (begun) {
        id = begun.id;
        return pk.assert(begun);
      }).then(function (cred) {
        return pk.post(form.getAttribute('data-passkey-finish'), params({ id: id, response: JSON.stringify(pk.toJSON(cred)) }));
      }).then(function (done) {
        say(done.message || 'Applied.');
        if (done.next && window.SeamConsole && window.SeamConsole.load) {
          return window.SeamConsole.load(done.next, { history: 'push', source: 'query' });
        }
      }).catch(function (err) {
        say(pk.refusal(err));
      }).finally(function () { go.disabled = false; });
    });
  }

  // The families' dialogs: New family, and each open family's Edit. A picker
  // counts what is chosen and refuses an empty choice, and its filter
  // narrows the list as the owner types. The new family's level renames its
  // button (Create family, or Preview the fence) and, while Open is chosen,
  // hides the projects that are fenced themselves: those join only a fenced
  // family, as compartments. Closing a dialog puts its forms back.
  function chosen(form) {
    return [].slice.call(form.querySelectorAll('[data-family-option] input[type="checkbox"]')).filter(function (box) {
      return box.checked && !box.disabled;
    }).length;
  }
  function levelOf(form) {
    var level = form.querySelector('input[name="level"]:checked');
    return level ? level.value : 'open';
  }
  function refresh(form) {
    var filter = form.querySelector('[data-family-filter]');
    var q = filter ? filter.value.trim().toLowerCase() : '';
    var open = levelOf(form) === 'open';
    form.querySelectorAll('[data-family-option]').forEach(function (option) {
      var box = option.querySelector('input');
      var out = open && option.hasAttribute('data-family-fenced');
      if (out) box.checked = false;
      box.disabled = out;
      option.hidden = out || (q !== '' && option.textContent.toLowerCase().indexOf(q) === -1);
    });
    var submit = form.querySelector('[data-family-submit]');
    if (submit) submit.textContent = submit.getAttribute(open ? 'data-open-word' : 'data-fence-word');
    var label = form.querySelector('[data-family-selection]');
    var list = form.querySelector('[data-family-options]');
    if (label) { label.textContent = chosen(form) + ' selected'; label.classList.remove('is-error'); }
    if (list) list.classList.remove('has-error');
  }
  function wireForm(form) {
    if (form._seamFamily) return;
    form._seamFamily = true;
    form.addEventListener('change', function () { refresh(form); });
    form.addEventListener('input', function (e) { if (e.target.matches('[data-family-filter]')) refresh(form); });
    // Enter in the filter must not submit the form half chosen.
    form.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && e.target.matches('[data-family-filter]')) e.preventDefault();
    });
    form.addEventListener('submit', function (e) {
      if (chosen(form) > 0) return;
      e.preventDefault();
      var label = form.querySelector('[data-family-selection]');
      var list = form.querySelector('[data-family-options]');
      var filter = form.querySelector('[data-family-filter]');
      if (label) { label.textContent = 'Choose at least one project'; label.classList.add('is-error'); }
      if (list) list.classList.add('has-error');
      if (filter) filter.focus();
    });
    refresh(form);
  }
  function closeDialog(dialog) {
    if (typeof dialog.close === 'function') dialog.close();
    else dialog.removeAttribute('open');
  }
  function dialogs() {
    document.querySelectorAll('[data-family-form]').forEach(wireForm);
    document.querySelectorAll('[data-dialog-open]').forEach(function (button) {
      if (button._seamWired) return;
      button._seamWired = true;
      button.addEventListener('click', function () {
        var dialog = document.getElementById(button.getAttribute('data-dialog-open'));
        if (!dialog) return;
        if (typeof dialog.showModal === 'function') dialog.showModal();
        else dialog.setAttribute('open', '');
        var name = dialog.querySelector('input[name="name"]');
        if (name) name.focus();
      });
    });
    document.querySelectorAll('.fam-dialog').forEach(function (dialog) {
      if (dialog._seamWired) return;
      dialog._seamWired = true;
      dialog.addEventListener('click', function (e) {
        if (e.target === dialog || (e.target.closest && e.target.closest('[data-dialog-close]'))) closeDialog(dialog);
      });
      // The shared path reads a form as its submit event ends; the dialog
      // closes after that, so the answer lands on a page with no dialog up.
      dialog.addEventListener('submit', function (e) {
        if (!e.defaultPrevented) setTimeout(function () { closeDialog(dialog); }, 0);
      });
      dialog.addEventListener('close', function () {
        dialog.querySelectorAll('form').forEach(function (form) {
          form.reset();
          if (form.matches('[data-family-form]')) refresh(form);
        });
      });
    });
  }
  enhance();
  dialogs();
  document.addEventListener('seam:content-updated', function () { enhance(); dialogs(); });
})();
