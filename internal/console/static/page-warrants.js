(function () {
  var pk = window.SeamPasskey;
  function refresh() {
    if (window.SeamConsole && window.SeamConsole.load) {
      return window.SeamConsole.load(location.href, { history: 'replace', source: 'query' });
    }
    return Promise.resolve(false);
  }
  // The re-check (warrants_recheck.go). What the executor flagged can be a
  // minute old, so an open page asks it to look again, and holds the sign
  // buttons until it answers or the wait ends. asking is the ask under way:
  // held while the buttons wait. An answer that comes after the wait, up to
  // the ask's lapse, still updates the page. The hold is the page's alone, so
  // whatever goes wrong here ends with the buttons back.
  // A check the config calls slow (data-slow, how long it takes) outlasts the
  // wait as a rule. Its page says so, shows the flags it has with their age,
  // and says nothing that reads as a fault when the wait ends.
  var asking = null;
  function el(id) { return document.getElementById(id); }
  function arm(on) {
    document.querySelectorAll('[data-wr-arm]').forEach(function (b) { b.disabled = !on; });
  }
  function tell(msg, again) {
    var line = el('wr-recheck-say'), go = el('wr-recheck-go');
    if (line) line.textContent = msg;
    if (go) go.hidden = !again;
  }
  // showAge says how old the last answer is, and keeps saying it: a page left
  // open is as stale as one that was never checked.
  var ageTimer = null;
  function showAge(seconds, what) {
    clearInterval(ageTimer);
    var from = performance.now() - seconds * 1000;
    function draw() {
      var line = el('wr-recheck-age');
      if (!line) { clearInterval(ageTimer); return; }
      var s = Math.max(0, Math.round((performance.now() - from) / 1000));
      var text = (what || 'Checked') + ' ' + (s < 60 ? s + ' s' : s < 3600 ? Math.floor(s / 60) + ' min' : Math.floor(s / 3600) + ' h') + ' ago.';
      if (line.textContent !== text) line.textContent = text;
    }
    draw();
    ageTimer = setInterval(draw, 1000);
  }
  function flagsSoFar(box) {
    var flags = box.getAttribute('data-flags');
    return flags ? ' The flags so far: ' + flags + '.' : ' It has posted no flags yet.';
  }
  function release(mine) {
    if (!mine.held) return;
    mine.held = false;
    clearTimeout(mine.timer);
    arm(true);
  }
  // redraw brings the page's flags up to date. The Sign card is left as it is
  // while it is still open: a signature may be pasted there, or a ceremony on.
  function redraw(closed) {
    var card = el('sign');
    if (card && !closed) card.setAttribute('data-live-skip', '');
    function done() { if (card) card.removeAttribute('data-live-skip'); }
    return refresh().then(done, done);
  }
  function answered(mine, got) {
    var box = el('wr-recheck');
    asking = null;
    release(mine);
    if (got.closed || !box) { redraw(true); return; }
    var flags = got.flags.length ? got.flags.join(', ') : 'none';
    var changed = got.seen !== box.getAttribute('data-seen');
    box.setAttribute('data-seen', got.seen);
    box.setAttribute('data-flags', flags);
    box.removeAttribute('data-posted'); // from here on the age is the check's own
    box.classList.toggle('is-changed', changed);
    tell(changed ? 'The executor checked again, and its flags changed. Now: ' + flags + '.'
      : 'The executor checked again. Its flags are the same: ' + flags + '.', true);
    showAge(got.age_s);
    redraw(false);
  }
  function watch(mine) {
    if (asking !== mine) return;
    var box = el('wr-recheck');
    if (!box || Date.now() > mine.lapses) {
      asking = null;
      release(mine);
      if (box && mine.slow) tell('No newer flags yet.' + flagsSoFar(box) + ' Check again for a newer look.', true);
      return;
    }
    fetch(mine.path + '?at=' + encodeURIComponent(mine.at), {
      credentials: 'same-origin', cache: 'no-store', headers: { 'Accept': 'application/json' }
    }).then(function (res) { return res.ok ? res.json() : null; }).catch(function () { return null; }).then(function (got) {
      if (asking !== mine) return;
      if (got && (got.closed || got.waiting === 0)) { answered(mine, got); return; }
      if (got) { mine.waiting = got.waiting; mine.asked = got.asked; }
      setTimeout(function () { watch(mine); }, 1000);
    });
  }
  function recheck() {
    var box = el('wr-recheck');
    // An ask that no longer holds the buttons gives way to a new one: its watch and its reply then find
    // themselves replaced, and stop.
    if (!box || (asking && asking.held) || !pk || pk.busy()) return;
    var wait = parseInt(box.getAttribute('data-wait'), 10) || 0;
    var slow = box.getAttribute('data-slow');
    var mine = asking = { held: true, slow: slow, path: box.getAttribute('data-base') + '/recheck', lapses: Date.now() + 60000 };
    arm(false);
    box.classList.remove('is-changed');
    tell('Asking the executor to check this again' + (slow ? ', which takes ' + slow : '') +
      '. You can sign once it answers, or in ' + wait + ' s.' + (slow ? flagsSoFar(box) : ''), false);
    if (slow && box.hasAttribute('data-posted')) {
      showAge(parseInt(box.getAttribute('data-posted'), 10) + (performance.now() - box._seamDrawn) / 1000, 'Posted');
    }
    mine.timer = setTimeout(function () {
      if (!mine.held) return;
      release(mine);
      if (slow) {
        tell('This check takes ' + slow + '. You can sign now, or wait: the page updates when the executor answers.' +
          flagsSoFar(box) + ' It checks everything again before it acts.', false);
        return;
      }
      var some = mine.waiting < mine.asked;
      tell((some ? 'In ' + wait + ' s the executor checked only ' + (mine.asked - mine.waiting) + ' of ' + mine.asked + ' again'
        : 'The executor did not answer in ' + wait + ' s') +
        ', so its flags may be out of date. It checks everything again before it acts.', true);
    }, wait * 1000);
    pk.post(mine.path, {}).then(function (got) {
      if (asking !== mine) return;
      if (!got.asked) { asking = null; release(mine); tell('', false); return; }
      mine.at = got.at;
      mine.lapses = Date.now() + got.lapse_s * 1000;
      watch(mine);
    }).catch(function (err) {
      if (asking !== mine) return;
      asking = null;
      release(mine);
      tell('The executor could not be asked to check this again: ' + pk.refusal(err), true);
    });
  }
  // A page opened in a background tab asks once it is seen.
  function recheckOnceSeen() {
    if (!document.hidden) { recheck(); return; }
    document.addEventListener('visibilitychange', function seen() {
      if (document.hidden) return;
      document.removeEventListener('visibilitychange', seen);
      recheck();
    });
  }
  function enhance() {
    var box = el('wr-recheck');
    if (box && !box._seamWired) {
      box._seamWired = true;
      box._seamDrawn = performance.now();
      el('wr-recheck-go').addEventListener('click', recheck);
      recheckOnceSeen();
    }
    if (asking && asking.held) arm(false); // a redraw gives the buttons back enabled
    // A batch takes at most its cap: past it, the other boxes wait.
    var batch = document.querySelector('[data-wr-batch]');
    if (batch && !batch._seamWired) {
      batch._seamWired = true;
      var max = parseInt(batch.getAttribute('data-max'), 10) || 0;
      var picks = batch.querySelectorAll('[data-wr-pick]');
      var go = document.getElementById('wr-batch-go');
      var sync = function () {
        var n = 0, i;
        for (i = 0; i < picks.length; i++) if (picks[i].checked) n++;
        for (i = 0; i < picks.length; i++) picks[i].disabled = !picks[i].checked && max > 0 && n >= max;
        if (go) go.disabled = n === 0;
      };
      for (var i = 0; i < picks.length; i++) picks[i].addEventListener('change', sync);
      sync();
    }
    var status = document.getElementById('wr-status');
    function say(msg) { if (status) status.textContent = msg; }
    // An SSH signature from a file: its text goes into the field, and the
    // form posts it as if pasted.
    var file = document.querySelector('[data-wr-sig-file]');
    if (file && !file._seamWired) {
      file._seamWired = true;
      file.addEventListener('change', function () {
        var f = file.files && file.files[0];
        if (!f) return;
        if (f.size > 16384) { say('That file is too large to be an SSH signature.'); return; }
        f.text().then(function (text) {
          var area = file.form && file.form.querySelector('textarea[name="signature"]');
          if (area) area.value = text;
          file.value = '';
          say('Read ' + f.name + '. Attach it to sign.');
        });
      });
    }
    var form = document.getElementById('wr-passkey-form');
    if (!form || form._seamWired || !pk) return;
    form._seamWired = true;
    var btn = document.getElementById('wr-passkey-go');
    // The page's own address: a batch page drawn in place over the queue is
    // wired before navigation.js moves location to it.
    var base = form.getAttribute('data-base');
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (asking && asking.held) return;
      if (!pk.supported()) { say('This browser cannot use a passkey here.'); return; }
      btn.disabled = true;
      say('Follow your browser\'s prompt.');
      pk.post(base + '/passkey/begin', {}).then(function (begun) {
        return pk.assert(begun);
      }).then(function (cred) {
        say('Checking the signature...');
        return pk.post(base + '/passkey/finish', { response: JSON.stringify(pk.toJSON(cred)) });
      }).then(function (done) {
        var n = (done.signed || []).length;
        say(n > 1 ? 'Signed ' + n + ' warrants. Their executors may claim them now.' : 'Signed. Its executor may claim it now.');
        return refresh();
      }).catch(function (err) {
        say(pk.refusal(err));
      }).finally(function () { btn.disabled = false; });
    });
  }
  enhance();
  document.addEventListener('seam:content-updated', enhance);
})();
