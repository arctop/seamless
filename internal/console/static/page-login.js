/* Passkey sign-in (internal/console/signin.go). The sign-in is bound to this
   browser's key, which the service worker proves on every request
   (browserkey.js, sw.js), so the key and the worker are set up first, and the
   two ceremony POSTs are page fetches the worker signs. */
(function () {
  'use strict';
  var form = document.getElementById('signin-form');
  var status = document.getElementById('signin-status');
  var next = (form && form.getAttribute('data-next')) || '/console/';
  function say(msg) { if (status) status.textContent = msg; }
  var keySetup = null;
  function keyReady() {
    if (!window.SeamBrowserKey) return Promise.reject(new Error('This page did not load the browser key: reload it and try again.'));
    if (!keySetup) keySetup = window.SeamBrowserKey.ready().catch(function (err) { keySetup = null; throw err; });
    return keySetup;
  }
  // A page drawn without the browser's proof (a hard reload skips the
  // worker): once the worker signs, ask for the page again. Once a minute per
  // tab at most, so a browser whose worker never signs is not sent round.
  if (document.documentElement.getAttribute('data-browser-proof') === 'missing') {
    var mark = 'seamless-signin-recheck', last = 0;
    try { last = +sessionStorage.getItem(mark) || 0; } catch (e) {}
    if (Date.now() - last > 60000) {
      try { sessionStorage.setItem(mark, String(Date.now())); } catch (e) {}
      say('Checking this browser\'s sign-in...');
      keyReady().then(function () { location.replace(next); }, function (err) { say(err && err.message ? err.message : 'This browser cannot hold a console sign-in here.'); });
    }
  } else if (window.SeamBrowserKey && window.SeamBrowserKey.supported()) {
    keyReady().catch(function () {}); // ready before the click; a failure is said then
  }
  if (!form) return;
  form.addEventListener('submit', function (e) {
    e.preventDefault();
    if (!window.SeamPasskey || !window.SeamPasskey.supported()) { say('This browser cannot use a passkey here.'); return; }
    var go = document.getElementById('signin-go');
    var ticket = '';
    go.disabled = true;
    say('Follow your browser\'s prompt.');
    keyReady().then(function () {
      return window.SeamPasskey.post('/console/signin/begin', {});
    }).then(function (begun) {
      ticket = begun.ticket;
      return window.SeamPasskey.assert(begun);
    }).then(function (cred) {
      return window.SeamPasskey.post('/console/signin/finish', { ticket: ticket, next: next, response: JSON.stringify(window.SeamPasskey.toJSON(cred)) });
    }).then(function (done) {
      say('Signed in.');
      location.assign(done.next || next); // signing in is a real view transition
    }).catch(function (err) {
      say(window.SeamPasskey.refusal(err));
    }).finally(function () { go.disabled = false; });
  });
})();
/* The terminal sign-in (internal/console/signin_terminal.go): this browser
   begins it under a cookie bound to its key and shows the code, in steps;
   the owner approves the code on the server as the daemon's account, and this
   page, asking with its own cookie and proof, finds itself signed in. */
(function () {
  'use strict';
  var go = document.getElementById('terminal-go');
  if (!go) return;
  var status = document.getElementById('terminal-status');
  var box = document.getElementById('terminal-command');
  var text = document.getElementById('terminal-command-text');
  var copy = document.getElementById('terminal-command-copy');
  var form = document.getElementById('signin-form');
  var next = (form && form.getAttribute('data-next')) || '/console/';
  var timer = null;
  function say(msg) { status.textContent = msg; }
  // step marks the steps: those before n done, n under way, the rest to come.
  function step(n) {
    var items = document.querySelectorAll('#terminal-steps > .steps-item');
    for (var i = 0; i < items.length; i++) {
      var state = i + 1 < n ? 'done' : i + 1 === n ? 'now' : 'todo';
      items[i].classList.remove('is-done', 'is-now', 'is-todo');
      items[i].classList.add('is-' + state);
      if (state === 'now') items[i].setAttribute('aria-current', 'step');
      else items[i].removeAttribute('aria-current');
    }
  }
  function poll(id) {
    fetch('/console/signin/terminal/status?id=' + encodeURIComponent(id) + '&next=' + encodeURIComponent(next),
      { credentials: 'same-origin', cache: 'no-store', headers: { 'Accept': 'application/json' } }
    ).then(function (res) {
      return res.json().catch(function () { return {}; });
    }).then(function (d) {
      if (d.state === 'signed-in') { step(4); say('Signed in.'); location.assign(d.next || next); return; }
      if (d.state === 'pending') { timer = setTimeout(function () { poll(id); }, 2000); return; }
      go.disabled = false;
      say(d.error || (d.state === 'expired' ? 'The code expired before it was approved: show a new one.' : 'This sign-in ended: show a new code.'));
    }, function () { timer = setTimeout(function () { poll(id); }, 4000); });
  }
  go.addEventListener('click', function () {
    if (!window.SeamBrowserKey || !window.SeamBrowserKey.supported()) { say('This browser cannot hold a console sign-in here.'); return; }
    go.disabled = true;
    if (timer) clearTimeout(timer);
    say('Getting a code...');
    window.SeamBrowserKey.ready().then(function () {
      return window.SeamPasskey.post('/console/signin/terminal/begin', {});
    }).then(function (begun) {
      var seen = begun.browser || {};
      document.getElementById('terminal-code').textContent = begun.code;
      document.getElementById('terminal-minutes').textContent = 'It works for ' + begun.minutes + ' minutes.';
      text.textContent = begun.command;
      copy.setAttribute('data-copy', begun.command);
      document.getElementById('terminal-browser').textContent = 'It shows this browser as ' + (seen.user_agent || 'no browser name') +
        ', from ' + (seen.address || 'an unknown address') + ': say yes only if that matches. This page signs in once it is approved.';
      step(2);
      box.hidden = false;
      go.setAttribute('aria-expanded', 'true');
      say('Waiting for the code ' + begun.code + ' to be approved on the server.');
      poll(begun.id);
    }).catch(function (err) {
      go.disabled = false;
      say(err && err.message ? err.message : 'Something went wrong. Nothing changed.');
    });
  });
})();
