(function () {
  // Opening and closing: one passkey over the daemon's hash of exactly the
  // choices posted. Deny posts with the owner's hands and no passkey.
  var pk = window.SeamPasskey;
  function say(msg) { var s = document.getElementById('bc-status'); if (s) s.textContent = msg; }
  function reload() {
    if (window.SeamConsole && window.SeamConsole.load) {
      return window.SeamConsole.load(location.href, { history: 'replace', source: 'query' });
    }
    location.reload();
  }
  function wire(form) {
    if (!form || form._seamWired || !pk) return;
    form._seamWired = true;
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (!pk.supported()) { say('This browser cannot use a passkey here.'); return; }
      var data = new FormData(form);
      var params = function (extra) {
        var p = new URLSearchParams();
        data.forEach(function (v, k) { p.append(k, v); });
        Object.keys(extra || {}).forEach(function (k) { p.append(k, extra[k]); });
        return p;
      };
      var buttons = form.querySelectorAll('button');
      buttons.forEach(function (b) { b.disabled = true; });
      var held = window.SEAM_NO_LIVE_REFRESH;
      window.SEAM_NO_LIVE_REFRESH = true;
      say('Follow your browser\'s prompt.');
      var id = '';
      pk.post(form.getAttribute('data-passkey-begin'), params()).then(function (begun) {
        id = begun.id;
        return pk.assert(begun);
      }).then(function (cred) {
        return pk.post(form.getAttribute('data-passkey-finish'), params({ id: id, response: JSON.stringify(pk.toJSON(cred)) }));
      }).then(function (done) {
        say(done.message || 'Done.');
        return reload();
      }).catch(function (err) {
        say(pk.refusal(err));
      }).finally(function () {
        window.SEAM_NO_LIVE_REFRESH = held;
        buttons.forEach(function (b) { b.disabled = false; });
      });
    });
  }
  function wireDeny() {
    var b = document.querySelector('[data-bc-deny]');
    if (!b || b._seamWired || !pk) return;
    b._seamWired = true;
    b.addEventListener('click', function () {
      b.disabled = true;
      pk.post(b.getAttribute('data-bc-deny'), new URLSearchParams()).then(function (done) {
        say(done.message || 'Denied.');
        return reload();
      }).catch(function (err) {
        say(pk.refusal(err));
      }).finally(function () { b.disabled = false; });
    });
  }
  function enhance() {
    wire(document.getElementById('bc-open'));
    wire(document.getElementById('bc-close'));
    wireDeny();
  }
  enhance();
  document.addEventListener('seam:content-updated', enhance);
})();
