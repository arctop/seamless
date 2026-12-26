/* Add a passkey (internal/console/signin.go): create the passkey, then wait
   for the owner to approve the code it is shown with. The page is never
   reloaded; it asks after its passkey every couple of seconds. */
(function () {
  'use strict';
  var form = document.getElementById('passkey-add-form');
  if (!form) return;
  var status = document.getElementById('passkey-add-status');
  var go = document.getElementById('passkey-add-go');
  var wait = document.getElementById('passkey-add-wait');
  var waiting = null;
  function say(msg) { status.textContent = msg; }
  function stop() { if (waiting) clearTimeout(waiting.timer); waiting = null; }
  // step marks the steps: those before n done, n under way, the rest to come
  // (n past the last marks every one done).
  function step(n) {
    var items = document.querySelectorAll('#passkey-add-steps > .steps-item');
    for (var i = 0; i < items.length; i++) {
      var state = i + 1 < n ? 'done' : i + 1 === n ? 'now' : 'todo';
      items[i].classList.remove('is-done', 'is-now', 'is-todo');
      items[i].classList.add('is-' + state);
      if (state === 'now') items[i].setAttribute('aria-current', 'step');
      else items[i].removeAttribute('aria-current');
    }
  }
  function check(url) {
    if (!waiting || waiting.url !== url) return;
    fetch(url, { credentials: 'same-origin', headers: { 'Accept': 'application/json' } }).then(function (res) {
      return res.json();
    }).then(function (data) {
      if (!waiting || waiting.url !== url) return;
      switch (data.state) {
        case 'pending':
          waiting.timer = setTimeout(function () { check(url); }, 2000);
          return;
        case 'enrolled':
          stop();
          wait.hidden = true;
          step(4);
          status.textContent = '';
          var done = document.createElement('a');
          done.href = '/console/login';
          done.textContent = 'Sign in now';
          status.appendChild(document.createTextNode('Added "' + data.name + '". '));
          status.appendChild(done);
          return;
        case 'ended':
          stop();
          wait.hidden = true;
          step(1);
          say('Every passkey was reset on the server while this one waited. Nothing was added: create it again.');
          return;
        default:
          stop();
          wait.hidden = true;
          step(1);
          say('The code stopped waiting before it was approved: it expired, or newer passkeys added from this address took its place. Nothing was added: create the passkey again for a new code.');
      }
    }).catch(function () {
      if (!waiting || waiting.url !== url) return;
      say('Could not reach the console to check on the code; still waiting.');
      waiting.timer = setTimeout(function () { check(url); }, 2000);
    });
  }
  form.addEventListener('submit', function (e) {
    e.preventDefault();
    if (!window.SeamPasskey || !window.SeamPasskey.supported()) { say('This browser cannot make a passkey here.'); return; }
    stop();
    var name = document.getElementById('passkey-name').value;
    var ticket = '';
    wait.hidden = true;
    step(1);
    go.disabled = true;
    say('Follow your browser\'s prompt to create the passkey.');
    window.SeamPasskey.post('/console/passkeys/add/begin', { name: name }).then(function (begun) {
      ticket = begun.ticket;
      return window.SeamPasskey.create(begun);
    }).then(function (cred) {
      say('Checking the new passkey...');
      return window.SeamPasskey.post('/console/passkeys/add/finish', { ticket: ticket, name: name, response: JSON.stringify(window.SeamPasskey.toJSON(cred)) });
    }).then(function (added) {
      document.getElementById('passkey-add-code').textContent = added.code;
      document.getElementById('passkey-add-command').textContent = added.command;
      document.getElementById('passkey-add-command-copy').setAttribute('data-copy', added.command);
      document.getElementById('passkey-add-fingerprint').textContent = added.fingerprint;
      wait.hidden = false;
      step(2);
      say('The passkey exists and waits for your approval on the server.');
      var url = '/console/passkeys/add/status?id=' + encodeURIComponent(added.id);
      waiting = { url: url, timer: null };
      waiting.timer = setTimeout(function () { check(url); }, 2000);
    }).catch(function (err) {
      say(err && err.name === 'InvalidStateError' ?
        'This device already holds a passkey added here, perhaps synced from another of your devices: it signs in as it is. Nothing was added.' :
        window.SeamPasskey.refusal(err));
    }).finally(function () { go.disabled = false; });
  });
})();
