window.SEAM_NO_LIVE_REFRESH = true; // a ceremony or a code on screen must not be clobbered by a refresh
window.SEAM_NO_BUILD_RELOAD = true; // nor by the reload a new build asks for (layout.html): the build notice's Reload is the owner's
(function () {
  var pk = window.SeamPasskey;
  // Refresh the view in place (console-data-updates-never-reload-document).
  function refresh() {
    if (window.SeamConsole && window.SeamConsole.load) {
      return window.SeamConsole.load(location.href, { history: 'replace', source: 'query' });
    }
    return Promise.resolve(false);
  }
  function enhance() {
    var form = document.getElementById('devices-code-form');
    if (form && !form._seamWired && pk) {
      form._seamWired = true;
      var status = document.getElementById('devices-code-status');
      var go = document.getElementById('devices-code-go');
      // The code is shown from this answer and never put in a URL, so the
      // form does not go through the shared POST path.
      form.addEventListener('submit', function (e) {
        e.preventDefault();
        e.stopPropagation();
        go.disabled = true;
        status.textContent = '';
        pk.post('/console/devices/code', {}).then(function (minted) {
          document.getElementById('devices-code-value').textContent = minted.code;
          document.getElementById('devices-unix').textContent = minted.unix;
          document.getElementById('devices-windows').textContent = minted.windows;
          document.getElementById('devices-code').hidden = false;
        }).catch(function (err) {
          status.textContent = pk.refusal(err);
        }).finally(function () { go.disabled = false; });
      });
    }
    var said = document.getElementById('devices-approve-status');
    Array.prototype.forEach.call(document.querySelectorAll('form[data-device-approve]'), function (f) {
      if (f._seamWired || !pk) return;
      f._seamWired = true;
      var id = f.getAttribute('data-device-approve');
      var base = '/console/devices/' + encodeURIComponent(id) + '/approve';
      f.addEventListener('submit', function (e) {
        e.preventDefault();
        e.stopPropagation();
        if (!pk.supported()) { if (said) said.textContent = 'This browser cannot use a passkey here.'; return; }
        var button = f.querySelector('button');
        var ticket = '';
        button.disabled = true;
        if (said) said.textContent = 'Follow your browser\'s prompt.';
        pk.post(base + '/begin', {}).then(function (begun) {
          ticket = begun.ticket;
          return pk.assert(begun);
        }).then(function (cred) {
          return pk.post(base + '/finish', { ticket: ticket, response: JSON.stringify(pk.toJSON(cred)) });
        }).then(function (done) {
          if (said) said.textContent = (f.hasAttribute('data-in-place') ? 'Approved ' : 'Paired ') + done.name + '.';
          return refresh();
        }).catch(function (err) {
          if (said) said.textContent = pk.refusal(err);
        }).finally(function () { button.disabled = false; });
      });
    });
  }
  enhance();
  document.addEventListener('seam:content-updated', enhance);
})();
