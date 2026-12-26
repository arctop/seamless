window.SEAM_NO_LIVE_REFRESH = true; // an approval in progress must not be clobbered by a refresh
window.SEAM_NO_BUILD_RELOAD = true; // nor by the reload a new build asks for (layout.html): the build notice's Reload is the owner's
(function () {
  var pk = window.SeamPasskey;
  // Refresh the view in place (console-data-updates-never-reload-document):
  // the shared navigation fetches the page and morphs only what changed.
  function refresh() {
    if (window.SeamConsole && window.SeamConsole.load) {
      return window.SeamConsole.load(location.href, { history: 'replace', source: 'query' });
    }
    return Promise.resolve(false);
  }
  // Each control is wired once, by itself rather than by the page: a choice
  // morphs the same page in place (navigation.js keeps an element whose tag
  // matches), so a page-wide "already wired" mark would leave a control that
  // arrives with the new choice unwired.
  function wireOnce(el) {
    if (!el || el._seamWired) return false;
    el._seamWired = true;
    return true;
  }
  // segment is the choose form's first radio named name, null when it offers
  // none; checked is the value of the one selected, '' when none is.
  function segment(name, selected) {
    return document.querySelector('#access-choose input[name="' + name + '"]' + (selected ? ':checked' : ''));
  }
  function checked(name) {
    var el = segment(name, true);
    return el ? el.value : '';
  }
  function enhance() {
    var root = document.querySelector('[data-access-id]');
    if (!root) return;
    function say(msg) { var s = document.getElementById('access-status'); if (s) s.textContent = msg; }
    // A choice reloads the page for it (the form's data-seam-auto-submit):
    // until it lands, the passkey options on the page sign the previous
    // choice, so there is nothing to approve.
    var choose = document.getElementById('access-choose');
    if (wireOnce(choose)) choose.addEventListener('change', function () {
      var go = document.getElementById('access-approve');
      if (go) go.disabled = true;
    });
    // The passkey form signs the duration and the access selected: its
    // options were issued for them, so they are the ones sent with the
    // assertion. Every value is read when it is used, since a morph may
    // change them.
    var form = document.getElementById('access-form');
    if (wireOnce(form)) form.addEventListener('submit', function (e) {
      e.preventDefault();
      var id = document.querySelector('[data-access-id]').getAttribute('data-access-id');
      var raw = form.getAttribute('data-options');
      if (!raw || !pk || !pk.supported()) { say('This browser cannot use a passkey here.'); return; }
      var duration = form.getAttribute('data-duration'), access = form.getAttribute('data-access') || '';
      if ((checked('for') && checked('for') !== duration) || (segment('access') && checked('access') !== access)) {
        say('That choice is still loading. Approve once it shows.');
        return;
      }
      say('Follow your browser\'s prompt.');
      pk.assert({ options: JSON.parse(raw) }).then(function (cred) {
        var fields = { duration: duration, digest: form.getAttribute('data-digest'), response: JSON.stringify(pk.toJSON(cred)) };
        // The access the passkey signed, where the request offers a choice.
        if (access) fields.access = access;
        return pk.post('/console/access/' + id + '/approve', fields);
      }).then(function (done) {
        say('Approved ' + done.approved + ' for ' + done.project + '.');
        refresh();
      }).catch(function (err) {
        say(err && err.name === 'NotAllowedError' ? 'Canceled, or the authenticator timed out. Nothing was approved.' :
            (err && err.message ? err.message : 'Something went wrong. Nothing was approved.'));
      });
    });
    // Deny asks in the page first (the button's data-confirm, armed by
    // shell.js, which holds the first press back): this submit is the second.
    var deny = document.getElementById('access-deny-form');
    if (wireOnce(deny)) deny.addEventListener('submit', function (e) {
      e.preventDefault();
      var id = document.querySelector('[data-access-id]').getAttribute('data-access-id');
      if (!pk) { deny.submit(); return; }
      pk.post('/console/access/' + id + '/deny', {}).then(function () { refresh(); })
        .catch(function (err) { say(err.message); });
    });
  }
  enhance();
  document.addEventListener('seam:content-updated', enhance);
})();
