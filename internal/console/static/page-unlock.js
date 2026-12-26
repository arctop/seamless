window.SEAM_NO_LIVE_REFRESH = true; // a ceremony or a terminal approval in progress must not be clobbered by a refresh
window.SEAM_NO_BUILD_RELOAD = true; // nor by the reload a new build asks for (layout.html): the build notice's Reload is the owner's
(function () {
  var pk = window.SeamPasskey; // static/passkey.js: the ceremony's helpers
  // A failed passkey unlock, in this page's words.
  function refused(err) {
    if (err && err.name === 'NotAllowedError') return 'Canceled, or the authenticator timed out. Nothing was unlocked.';
    return err && err.message ? err.message : 'Something went wrong. Nothing was unlocked.';
  }
  // Refresh the view in place (console-data-updates-never-reload-document):
  // the shared navigation fetches the page and morphs only what changed.
  function refresh() {
    if (window.SeamConsole && window.SeamConsole.load) {
      return window.SeamConsole.load(location.href, { history: 'replace', source: 'query' });
    }
    return Promise.resolve(false);
  }
  function say(msg) {
    var status = document.getElementById('unlock-status');
    if (status) status.textContent = msg;
  }
  // An unlock belongs to this browser's key as well as its cookie, since the
  // cookie also reaches every other port of this host (browserkey.js). Set the
  // key and its service worker up first, so the begin and every request after
  // it carry the proof. It starts as the page loads (below), so a click finds
  // it done and the passkey prompt follows the click as closely as before.
  var keySetup = null;
  function keyReady() {
    if (!window.SeamBrowserKey) return Promise.reject(new Error('This page did not load the browser key: reload it and try again.'));
    if (!keySetup) keySetup = window.SeamBrowserKey.ready().catch(function (err) { keySetup = null; throw err; });
    return keySetup;
  }
  // The terminal path: begin, show the code, its time left and its command
  // as the door's steps, then ask the status endpoint every couple of seconds
  // until the terminal approves it. The status is read through this
  // browser's cookie, and the page itself is never reloaded: once live, it
  // refreshes in place as the passkey path does.
  var waiting = null; // { url, timer }: the code this page waits on
  function stopWaiting() {
    if (waiting) clearTimeout(waiting.timer);
    waiting = null;
  }
  // showTerminal swaps the door's actions for the terminal way's steps, and
  // back.
  function showTerminal(on) {
    var box = document.getElementById('unlock-terminal');
    var actions = document.getElementById('unlock-actions');
    if (box) box.hidden = !on;
    if (actions) actions.hidden = on;
  }
  function terminalOver(msg) {
    stopWaiting();
    showTerminal(false);
    say(msg);
  }
  // codeLeft draws the code's time left as kit.go's timeLeft does; shell.js
  // sees it added and counts it down.
  function codeLeft(iso, minutes) {
    var slot = document.getElementById('unlock-terminal-left');
    var clockIcon = document.getElementById('unlock-terminal-clock');
    if (!slot) return;
    var t = document.createElement('time');
    t.className = 'badge time-left warn';
    t.setAttribute('datetime', iso);
    t.setAttribute('data-left', '');
    t.setAttribute('data-clock', 'title');
    if (clockIcon && clockIcon.content) t.appendChild(clockIcon.content.cloneNode(true));
    var words = document.createElement('span');
    words.textContent = minutes + ' min left';
    t.appendChild(words);
    slot.textContent = '';
    slot.appendChild(t);
  }
  function schedule(url) {
    if (!waiting || waiting.url !== url) return;
    waiting.timer = setTimeout(function () { check(url); }, 2000);
  }
  function check(url) {
    if (!waiting || waiting.url !== url) return;
    if (!document.getElementById('unlock-terminal-form')) { stopWaiting(); return; } // the page moved on
    fetch(url, { credentials: 'same-origin', headers: { 'Accept': 'application/json' } }).then(function (res) {
      if (res.status === 401) return { state: 'signed-out' };
      return res.json();
    }).then(function (data) {
      if (!waiting || waiting.url !== url) return; // a newer code took over
      if (!data.state) {
        terminalOver(data.error || 'Something went wrong. Nothing was unlocked: start again for a new code.');
        return;
      }
      switch (data.state) {
        case 'pending':
          schedule(url);
          return;
        case 'live':
          stopWaiting();
          say('Unlocked ' + data.unlocked + ' in this browser.');
          refresh();
          return;
        case 'signed-out':
          terminalOver('Your console sign-in ended: sign in again, then start over. Nothing was unlocked here.');
          return;
        case 'ended':
          terminalOver('This unlock ended before it was approved. Nothing was unlocked: start again for a new code.');
          return;
        default:
          terminalOver('The code expired before a terminal approved it. Nothing was unlocked: start again for a new code.');
      }
    }).catch(function () {
      if (!waiting || waiting.url !== url) return;
      say('Could not reach the console to check on the code; still waiting.');
      schedule(url);
    });
  }
  function enhanceTerminal() {
    var form = document.getElementById('unlock-terminal-form');
    if (!form || form._seamWired) return;
    form._seamWired = true;
    var base = '/console/unlock/' + encodeURIComponent(form.getAttribute('data-project'));
    var cancel = document.getElementById('unlock-terminal-cancel');
    if (cancel) cancel.addEventListener('click', function () {
      terminalOver('Canceled. Nothing was unlocked, and the code expires unused.');
    });
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      stopWaiting();
      var go = document.getElementById('unlock-terminal-go');
      if (go) go.disabled = true;
      say('Starting the unlock.');
      keyReady().then(function () {
        return pk.post(base + '/terminal', {});
      }).then(function (begun) {
        document.getElementById('unlock-terminal-code').textContent = begun.code;
        document.getElementById('unlock-terminal-command').textContent = begun.command;
        var copy = document.getElementById('unlock-terminal-copy');
        if (copy) copy.setAttribute('data-copy', begun.command);
        codeLeft(begun.pending_until, begun.minutes);
        showTerminal(true);
        say('Waiting for the terminal to approve code ' + begun.code + '.');
        var url = base + '/terminal?id=' + encodeURIComponent(begun.id);
        waiting = { url: url, timer: null };
        schedule(url);
      }).catch(function (err) {
        say(err && err.message ? err.message : 'Something went wrong. Nothing was unlocked.');
      }).finally(function () { if (go) go.disabled = false; });
    });
  }
  function enhance() {
    if (!pk) return;
    if (document.getElementById('unlock-terminal-form') && window.SeamBrowserKey && window.SeamBrowserKey.supported()) {
      keyReady().catch(function () {}); // reported on the click, if it still fails then
    }
    enhanceTerminal();
    var form = document.getElementById('unlock-form');
    if (!form || form._seamWired) return;
    form._seamWired = true;
    var go = document.getElementById('unlock-go');
    var base = '/console/unlock/' + encodeURIComponent(form.getAttribute('data-project'));
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (!pk.supported()) { say('This browser cannot use a passkey here.'); return; }
      var id = '';
      go.disabled = true;
      say('Follow your browser\'s prompt.');
      keyReady().then(function () {
        return pk.post(base + '/begin', {});
      }).then(function (begun) {
        id = begun.id;
        return pk.assert(begun);
      }).then(function (cred) {
        return pk.post(base + '/finish', { id: id, response: JSON.stringify(pk.toJSON(cred)) });
      }).then(function (done) {
        say('Unlocked ' + done.unlocked + ' in this browser.');
        refresh();
      }).catch(function (err) {
        say(refused(err));
      }).finally(function () { go.disabled = false; });
    });
  }
  enhance();
  document.addEventListener('seam:content-updated', enhance);
})();
