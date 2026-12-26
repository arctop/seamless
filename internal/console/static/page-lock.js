window.SEAM_NO_LIVE_REFRESH = true; // a ceremony in progress must not be clobbered by a refresh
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
  // steps moves the change's steps on, one state per step ("done", "now" or
  // "todo"), drawing them as the kit's "steps" partial does.
  function steps(states) {
    var box = document.getElementById('lock-steps');
    var check = document.getElementById('lock-check');
    if (!box) return;
    box.hidden = false;
    var ready = document.getElementById('lock-ready');
    if (ready) ready.hidden = true;
    var items = box.querySelectorAll('.steps-item');
    for (var i = 0; i < items.length; i++) {
      var state = states[i] || 'todo';
      var li = items[i];
      li.className = 'steps-item is-' + state;
      if (state === 'now') li.setAttribute('aria-current', 'step');
      else li.removeAttribute('aria-current');
      var mark = li.querySelector('.steps-mark');
      if (mark) {
        mark.textContent = '';
        if (state === 'done' && check && check.content) mark.appendChild(check.content.cloneNode(true));
        else mark.textContent = String(i + 1);
      }
      var label = li.querySelector('.steps-label');
      var sr = label && label.querySelector('.steps-sr');
      if (state === 'done' && label && !sr) {
        sr = document.createElement('span');
        sr.className = 'steps-sr';
        sr.textContent = ' (done)';
        label.appendChild(sr);
      } else if (state !== 'done' && sr) {
        sr.remove();
      }
    }
  }
  function enhance() {
    var form = document.getElementById('lock-form');
    if (!form || form._seamWired || !pk) return;
    form._seamWired = true;
    var status = document.getElementById('lock-status');
    var go = document.getElementById('lock-go');
    function say(msg) { if (status) status.textContent = msg; }
    var action = form.getAttribute('data-action');
    var base = '/console/lock/' + encodeURIComponent(form.getAttribute('data-project'));
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (!pk.supported()) { say('This browser cannot use a passkey here.'); return; }
      var id = '', before = '';
      go.disabled = true;
      say('Follow your browser\'s prompt.');
      pk.post(base + '/begin', { action: action }).then(function (begun) {
        id = begun.id;
        return pk.assert(begun);
      }).then(function (cred) {
        return pk.instance().then(function (i) {
          before = i;
          return pk.post(base + '/finish', { id: id, action: action, response: JSON.stringify(pk.toJSON(cred)) });
        });
      }).then(function (done) {
        if (!done.restarting) {
          steps(['done', 'todo', 'todo']);
          say('Saved. It takes effect when Seamless next restarts.');
          return refresh();
        }
        steps(['done', 'now', 'todo']);
        say('Saved. Seamless is restarting to apply it.');
        return pk.waitForRestart(before, 60).then(function (back) {
          if (!back) { say('Seamless has not come back yet. Check it, then reopen this page.'); return false; }
          steps(['done', 'done', 'done']);
          say(action === 'remove' ? 'Done: the lock is removed.' : 'Done: the project is locked.');
          return refresh();
        });
      }).catch(function (err) {
        say(pk.refusal(err));
      }).finally(function () { go.disabled = false; });
    });
  }
  enhance();
  document.addEventListener('seam:content-updated', enhance);
})();
