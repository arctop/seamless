SeamConsole.page('page-proposals.js', function (main, life) {
  // Under peer_auth: one passkey over the batch's hash. Begin and finish post
  // the selection with each step's content hash; the daemon reads each step
  // again and refuses a hash that moved.
  var pk = window.SeamPasskey;
  function enhance() {
    var form = document.getElementById('proposals-form');
    if (!form || form._seamWired || !pk || !form.hasAttribute('data-passkey-begin')) return;
    form._seamWired = true;
    var status = document.getElementById('proposals-status');
    function say(msg) { if (status) status.textContent = msg; }
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (!pk.supported()) { say('This browser cannot use a passkey here.'); return; }
      var data = new FormData(form, e.submitter);
      var params = function (extra) {
        var p = new URLSearchParams();
        data.forEach(function (v, k) { p.append(k, v); });
        Object.keys(extra || {}).forEach(function (k) { p.append(k, extra[k]); });
        return p;
      };
      var buttons = form.querySelectorAll('button');
      buttons.forEach(function (b) { b.disabled = true; });
      // A refresh must not redraw the panel under a ceremony; a new build's
      // reload already waits for one (passkey.js busy, build.js).
      var free = life.set('SEAM_NO_LIVE_REFRESH', true);
      say('Follow your browser\'s prompt.');
      var id = '';
      pk.post(form.getAttribute('data-passkey-begin'), params()).then(function (begun) {
        id = begun.id;
        return pk.assert(begun);
      }).then(function (cred) {
        return pk.post(form.getAttribute('data-passkey-finish'), params({ id: id, response: JSON.stringify(pk.toJSON(cred)) }));
      }).then(function (done) {
        say(done.message || 'Approved.');
        if (life.live()) {
          return window.SeamConsole.load(location.href, { history: 'replace', source: 'query' });
        }
      }).catch(function (err) {
        say(pk.refusal(err));
      }).finally(function () {
        free();
        buttons.forEach(function (b) { b.disabled = false; });
      });
    });
  }
  enhance();
  life.on(document, 'seam:content-updated', enhance);
});
