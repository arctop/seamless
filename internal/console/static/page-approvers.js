window.SEAM_NO_LIVE_REFRESH = true; // a ceremony in progress must not be clobbered by a refresh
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
  // step marks the adding's steps: those before n done, n under way, the rest
  // still to come (n past the last marks every one done).
  function step(n) {
    var items = document.querySelectorAll('#approver-steps > .steps-item');
    for (var i = 0; i < items.length; i++) {
      var state = i + 1 < n ? 'done' : i + 1 === n ? 'now' : 'todo';
      items[i].classList.remove('is-done', 'is-now', 'is-todo');
      items[i].classList.add('is-' + state);
      if (state === 'now') items[i].setAttribute('aria-current', 'step');
      else items[i].removeAttribute('aria-current');
    }
  }
  function enhance() {
    var form = document.getElementById('approver-form');
    if (!form || form._seamWired || !pk) return;
    form._seamWired = true;
    var status = document.getElementById('approver-status');
    var go = document.getElementById('approver-go');
    var mint = document.getElementById('approver-mint');
    var command = document.getElementById('approver-command');
    var copy = document.getElementById('approver-command-copy');
    var haveCode = document.getElementById('approver-have-code');
    var codeForm = document.getElementById('approver-confirm');
    var code = document.getElementById('approver-code');
    var id = '';
    function say(msg) { status.textContent = msg; }
    haveCode.addEventListener('click', function () {
      codeForm.hidden = false;
      step(3);
      code.focus();
    });
    codeForm.addEventListener('submit', function (e) {
      e.preventDefault();
      var again = document.getElementById('approver-confirm-go');
      again.disabled = true;
      pk.post('/console/approvers/passkey/confirm', { id: id, code: code.value }).then(function (done) {
        codeForm.hidden = true;
        mint.hidden = true;
        step(4);
        say('Added "' + done.name + '". It approves from now on.');
        refresh();
      }).catch(function (err) {
        say(err && err.message ? err.message : 'Something went wrong. Nothing was enrolled.');
      }).finally(function () { again.disabled = false; });
    });
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (!pk.supported()) { say('This browser does not support passkeys.'); return; }
      var name = document.getElementById('approver-name').value;
      id = '';
      mint.hidden = true;
      codeForm.hidden = true;
      step(1);
      go.disabled = true;
      say('Starting...');
      pk.post('/console/approvers/passkey/begin', { name: name }).then(function (begun) {
        id = begun.id;
        say('Follow your browser\'s prompt to create the passkey.');
        return pk.create(begun);
      }).then(function (cred) {
        say('Checking the new passkey...');
        return pk.post('/console/approvers/passkey/finish', { id: id, response: JSON.stringify(pk.toJSON(cred)) });
      }).then(function (fin) {
        command.textContent = fin.command;
        copy.setAttribute('data-copy', fin.command);
        code.value = '';
        mint.hidden = false;
        step(2);
        say('The passkey exists. Make its code in your terminal, then enter it here.');
      }).catch(function (err) {
        say(err && err.name === 'InvalidStateError' ? 'That authenticator already holds one of your enrolled passkeys, and each passkey needs its own. Nothing was enrolled. Click Create passkey again and choose a different authenticator in your browser\'s prompt. A device sharing the same synced passkeys, such as a phone on the same iCloud Keychain, counts as the same authenticator.' :
            pk.refusal(err));
      }).finally(function () { go.disabled = false; });
    });
  }
  enhance();
  document.addEventListener('seam:content-updated', enhance);
  // Export for executors: the document arrives as a download, and the page
  // then says it is current.
  function enhanceExport() {
    var form = document.getElementById('warrant-keys-form');
    if (!form || form._seamWired) return;
    form._seamWired = true;
    var status = document.getElementById('warrant-keys-status');
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var go = document.getElementById('warrant-keys-go');
      if (go) go.disabled = true;
      fetch(form.action, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: '' })
        .then(function (res) {
          if (!res.ok) throw new Error('the export failed (' + res.status + ')');
          return res.blob();
        }).then(function (blob) {
          var a = document.createElement('a');
          a.href = URL.createObjectURL(blob);
          a.download = 'seamless-warrant-keys.json';
          document.body.appendChild(a);
          a.click();
          a.remove();
          setTimeout(function () { URL.revokeObjectURL(a.href); }, 1000);
          if (status) status.textContent = 'Exported seamless-warrant-keys.json. Check the fingerprints before an executor pins it.';
          return refresh();
        }).catch(function (err) {
          if (status) status.textContent = err && err.message ? err.message : 'The export failed.';
        }).finally(function () { if (go) go.disabled = false; });
    });
  }
  enhanceExport();
  document.addEventListener('seam:content-updated', enhanceExport);
})();
