SeamConsole.page('page-proposals.js', function (main, life) {
  // Under peer_auth: one passkey over the batch's hash. Begin and finish post
  // the selection with each step's content hash; the daemon reads each step
  // again and refuses a hash that moved. Leaving the page ends the prompt, and
  // nothing is posted after that.
  var pk = window.SeamPasskey;
  // On the way down, ahead of the in-place client, which posts what is left.
  life.on(document, 'submit', function (e) {
    var form = e.target;
    if (e.defaultPrevented || form.id !== 'proposals-form' || !pk || !form.hasAttribute('data-passkey-begin')) return;
    e.preventDefault();
    var view = life.view();
    function say(msg, tone) {
      var status = document.getElementById('proposals-status');
      if (view.aborted) window.SeamConsole.flash(msg, tone);
      else if (status) status.textContent = msg;
    }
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
    pk.post(form.getAttribute('data-passkey-begin'), params(), view).then(function (begun) {
      id = begun.id;
      return pk.assert(begun, view);
    }).then(function (cred) {
      view.throwIfAborted();
      return pk.post(form.getAttribute('data-passkey-finish'), params({ id: id, response: JSON.stringify(pk.toJSON(cred)) }));
    }).then(function (done) {
      say(done.message || 'Approved.');
      if (!view.aborted) return window.SeamConsole.load(location.href, { history: 'replace', source: 'query' });
    }).catch(function (err) {
      if (!err || err.name !== 'AbortError') say(pk.refusal(err), 'error');
    }).finally(function () {
      free();
      buttons.forEach(function (b) { b.disabled = false; });
    });
  }, true);
});
