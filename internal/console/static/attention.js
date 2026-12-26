/* What waits on the owner, said beyond the page in front of them
   (plan:console-next I4): the number on the tab's icon, a toast for a kind
   that rose, a notification for it while the console is out of sight, and the
   one request a minute that keeps the tabs of a browser right while none of
   them is in sight. navigation.js keeps the count in the title and loads this
   file when it is needed (attend); Settings loads it for its Notifications
   row.

   It works from one thing: the counts frame (sse.go), the sidebar's badges
   with how many of each kind wait, which navigation.js notes as news. A kind
   that rose is said in the fixed words below, with the screen that acts on
   it. The frame carries kinds and numbers only, so nothing here can say
   whose, or what. The first frame after a load is what is known, and a kind
   that falls and comes back within a minute did not rise.

   Out of sight. A hidden page lets its stream go (layout.html), so the count
   in a background tab would stand still. One hidden tab of the browser, the
   one that holds the lock "seamless-watch", asks for the frame once a minute:
   one short request that ends, never a connection a hidden page keeps open.
   navigation.js hands each answer to the other tabs. The tab first asks them
   whether one is in sight, and then asks the server nothing: that tab's
   stream feeds the others. A request with no answer in ten seconds is given
   up; each failure doubles the wait; a browser that is signed out stops
   asking until this tab is shown. A tab waits a whole minute after it takes
   the lock, so a change of tab never makes two requests in one minute.

   The locks and the notifications exist only on a secure address (https, or
   this computer's own). Over plain http from another computer nothing is
   asked, and the tab keeps the number it had. */
(function () {
  'use strict';
  if (window.SeamAttention) return;

  // The kinds (ownerneeds.Kinds; a test holds the two together), each with its
  // words and its screen.
  var ASKS = {
    'gates': { text: 'A gate waits on you.', href: '/console/tasks', label: 'Answer it' },
    'access': { text: 'An agent asks for access.', href: '/console/access', label: 'Review requests' },
    'held': { text: 'A write was held.', href: '/console/held', label: 'Review held writes' },
    'lock-declarations': { text: 'A lock declaration waits for you.', href: '/console/locks', label: 'Review declarations' },
    'step-approval': { text: 'A proposed task awaits your approval.', href: '/console/tasks', label: 'Review it' },
    'warrant-signature': { text: 'A warrant waits for your signature.', href: '/console/warrants', label: 'Review warrants' },
    'plan-approval': { text: 'A plan awaits your approval.', href: '/console/plans', label: 'Review plans' },
    'claims-lapsed': { text: 'A claim lapsed.', href: '/console/tasks', label: 'Review claims' },
    'claims-unclaimed': { text: 'A task is in progress with no claim.', href: '/console/tasks', label: 'Review tasks' },
    'board-conversation': { text: 'An agent asks for a board conversation.', href: '/console/board', label: 'Review it' },
    'device-pairing': { text: 'A computer waits to be paired.', href: '/console/devices', label: 'Review devices' }
  };
  var ASK_EVERY = 60000;    // one request a minute
  var ASK_TIMEOUT = 10000;
  var ASK_MOST = 960000;    // 16 minutes, after four failures in a row
  var SEEN_WAIT = 1500;     // how long another tab has to say it is in sight
  var FELL = 60000;         // a kind back within this did not rise
  var NOTIFY = 'seamless-notify';
  var shell = window.SeamConsole;

  /* ---- The icon --------------------------------------------------------------- */

  // favicon.svg's mark with the number on it, a dot past 99, as a data URL:
  // no number is a file. The amber is the console's warn, which its queues'
  // cards wear, and reads on a light and a dark tab bar at 16 pixels. The
  // digits are strokes in a box of 10 by 14, so no font and no text size of
  // this browser's decides how the number looks.
  var DIGITS = [
    'M5 1C.4 1 .4 13 5 13S9.6 1 5 1Z', 'M2 3.8 5.8 1V13', 'M1.4 4.2C1.4 0 8.6 0 8.6 4.2 8.6 7.4 1.4 9.6 1.4 13H8.8',
    'M1.4 2.4C4 0 8.6 1 8.2 4 8 6 6.2 6.6 4 6.6 7 6.6 8.8 8 8.6 10 8.2 13.8 3.4 13.8 1.2 11.6', 'M7 13V1L1 9.6H9.6',
    'M8.4 1H2.6L2 6.4C4.2 4.8 8.7 5.4 8.7 9 8.7 13.4 3.4 14 1.2 11.8',
    'M7.8 1C3 2 1.3 6 1.3 9 1.3 14.3 8.7 14.3 8.7 9 8.7 4.6 2.6 4.8 1.5 8.4', 'M1.2 1H8.8L4 13',
    'M5 6.6C1.2 6.6 1.2 1 5 1S8.8 6.6 5 6.6C.2 6.6 .2 13 5 13S9.8 6.6 5 6.6Z',
    'M2.2 13C7 12 8.7 8 8.7 5 8.7-.3 1.3-.3 1.3 5 1.3 9.4 7.4 9.2 8.5 5.6'
  ];
  var icon = document.querySelector('link[rel="icon"]');
  var plain = icon && icon.getAttribute('href');
  var drawn = 0;
  function mark() {
    var n = shell.waiting();
    if (!icon || n === drawn) return;
    drawn = n;
    var wide = n > 9;
    icon.setAttribute('href', !n ? plain : 'data:image/svg+xml,' + encodeURIComponent(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><clipPath id="tile"><rect width="32" height="32" rx="7"/></clipPath>' +
      '<g clip-path="url(#tile)"><rect width="32" height="32" fill="#3f56e8"/>' +
      '<path d="M20.5 -1 C20.5 12 11.5 20 11.5 33 L33 33 L33 -1 Z" fill="#2c3ec6"/>' +
      '<path d="M20.5 -1 C20.5 12 11.5 20 11.5 33" fill="none" stroke="#f7f6f2" stroke-width="2.6" stroke-linecap="round" stroke-dasharray="3.6 4.6"/></g>' +
      '<rect x="' + (wide ? 6 : 12) + '" y="10" width="' + (wide ? 26 : 20) + '" height="22" rx="7" fill="#f7c065"/>' +
      (n > 99 ? '' : '<g fill="none" stroke="#14151a" stroke-width="2.6" stroke-linejoin="round">' + String(n).split('').map(function (digit, at) {
        return '<path transform="translate(' + ((wide ? 7.8 : 16.6) + at * 11.6) + ' 13.2) scale(1.08)" d="' + DIGITS[digit] + '"/>';
      }).join('') + '</g>') + '</svg>'));
  }

  /* ---- What rose --------------------------------------------------------------- */

  // peaks: kind -> how many waited before it last fell, and when.
  var peaks = {};
  function rises() {
    var rose = [];
    while (shell.news.length > 1) {
      var before = shell.news.shift().needs;
      var now = shell.news[0];
      Object.keys(ASKS).forEach(function (kind) {
        var was = before[kind] || 0;
        var is = now.needs[kind] || 0;
        var peak = peaks[kind];
        var top = peak && now.at - peak.at < FELL ? Math.max(was, peak.n) : was;
        if (is < was) peaks[kind] = { n: top, at: now.at };
        if (is > top) rose.push(kind);
      });
    }
    return rose;
  }
  function attention() {
    mark();
    var rose = rises();
    if (rose.length) say(rose);
  }

  /* ---- Toasts ----------------------------------------------------------------- */

  // One toast a kind, one after the other, in the page's own toast
  // (navigation.js, tell). It waits for the page to be in sight and for the
  // toast that is up: Undo must not be lost to news. A kind that has nothing
  // left waiting by then is not said.
  var due = [];
  var next = null;
  function toasts() {
    clearTimeout(next);
    if (document.hidden) return;
    due = due.filter(function (kind) { return shell.news[0].needs[kind] > 0; });
    if (!due.length) return;
    if (!document.querySelector('#live-toast:not([hidden])')) {
      shell.tell(ASKS[due.shift()]);
    }
    next = setTimeout(toasts, 1000);
  }

  function say(rose) {
    rose.forEach(function (kind) { if (due.indexOf(kind) < 0) due.push(kind); });
    toasts();
    if (document.hidden && done && notifying()) {
      inSight().then(function (seen) { if (!seen && document.hidden) rose.forEach(notify); });
    }
  }

  /* ---- The hidden watch ------------------------------------------------------ */

  var place = null; // this tab's place in line for the lock
  var done = null;  // gives the lock back; set while this tab is the one that asks
  var wait = ASK_EVERY;
  var timer = null;
  // inSight asks the other tabs whether the owner has one in front of them:
  // navigation.js answers for a page in sight, at once.
  function inSight() {
    return new Promise(function (tell) {
      if (!window.BroadcastChannel) { tell(false); return; }
      var line = new BroadcastChannel('seamless-counts');
      var end = function (seen) { clearTimeout(limit); line.close(); tell(seen); };
      var limit = setTimeout(end, SEEN_WAIT, false);
      line.onmessage = function (event) { if (event.data === 'seen') end(true); };
      line.postMessage('seen?');
    });
  }
  function stand() {
    if (place || !navigator.locks) return;
    var mine = place = new AbortController();
    navigator.locks.request('seamless-watch', { signal: mine.signal }, function () {
      if (place !== mine) return null;
      return new Promise(function (give) { done = give; wait = ASK_EVERY; again(); });
    }).catch(function () {});
  }
  function leave() {
    clearTimeout(timer);
    if (place) place.abort();
    if (done) done();
    place = done = null;
  }
  function again() { clearTimeout(timer); timer = setTimeout(tick, wait); }
  function tick() {
    var mine = place;
    inSight().then(function (seen) {
      if (place !== mine) return;
      if (seen) { looked(); again(); return; } // the owner is looking at another tab
      ask(mine);
    });
  }
  function ask(mine) {
    var stop = new AbortController();
    var limit = setTimeout(function () { stop.abort(); }, ASK_TIMEOUT);
    var out = false;
    fetch('/console/events?feed=counts', {
      credentials: 'same-origin', headers: { Accept: 'application/json' }, redirect: 'manual', signal: stop.signal
    }).then(function (answer) {
      out = answer.status === 401 || answer.type === 'opaqueredirect';
      if (out) return;
      if (!answer.ok) throw new Error('http ' + answer.status);
      return answer.json().then(function (frame) {
        wait = ASK_EVERY;
        if (place === mine) shell.syncBadges(frame);
      });
    }).catch(function () { wait = Math.min(wait * 2, ASK_MOST); }).finally(function () {
      clearTimeout(limit);
      if (!out && place === mine) again();
    });
  }

  /* ---- Notifications --------------------------------------------------------- */

  // Off until the owner turns them on in Settings, in this browser; asked for
  // by that button and never on load. One a kind until the owner looks: the
  // tag keeps the system to one, and notes keeps this tab to one.
  var notes = {};
  function notifying() {
    try {
      return 'Notification' in window && Notification.permission === 'granted' && localStorage.getItem(NOTIFY) === 'on';
    } catch (e) { return false; }
  }
  function notify(kind) {
    if (!ASKS[kind] || notes[kind]) return;
    var note;
    try { note = new Notification('Seamless: ' + shell.needWords(), { body: ASKS[kind].text, tag: 'seamless-' + kind }); } catch (e) { return; }
    notes[kind] = note;
    note.onclick = function () {
      window.focus();
      looked();
      act(ASKS[kind].href);
    };
  }
  function looked() {
    Object.keys(notes).forEach(function (kind) { notes[kind].close(); });
    notes = {};
  }
  // The screen that acts opens in this tab, unless a field here, or in the
  // reading panel, holds words not sent yet: then it opens in one of its own.
  function act(href) {
    if (location.pathname === href) return;
    var typed = Array.prototype.some.call(document.querySelectorAll(':is(.main, #read-panel) :is(textarea, input)'), function (field) {
      return field.value !== field.defaultValue;
    });
    if (typed) window.open(href);
    else location.assign(href);
  }

  /* ---- Settings > Experience > Notifications (settings_attention.html) ------- */

  function row() {
    var here = document.querySelector('[data-notify]');
    if (!here) return;
    var state = !window.isSecureContext ? 'insecure' : !('Notification' in window) ? 'unsupported'
      : Notification.permission === 'denied' ? 'denied' : notifying() ? 'on' : 'off';
    var held = document.activeElement;
    here.querySelectorAll('[data-notify-state]').forEach(function (part) {
      part.hidden = part.getAttribute('data-notify-state') !== state;
    });
    // The button just pressed gives way to the other one, with the focus.
    var other = here.querySelector('[data-notify-set]:not([hidden])');
    if (other && held.hidden && here.contains(held)) other.focus();
  }
  function turn(on) {
    try {
      if (on) localStorage.setItem(NOTIFY, 'on');
      else localStorage.removeItem(NOTIFY);
    } catch (e) { shell.flash('This browser keeps no settings for the console, so notifications stay off.', 'error'); }
    row();
  }
  document.addEventListener('click', function (event) {
    var button = event.target.closest ? event.target.closest('[data-notify-set]') : null;
    if (!button) return;
    if (button.getAttribute('data-notify-set') === 'off') { turn(false); return; }
    Notification.requestPermission().then(function (answer) {
      if (answer === 'granted') turn(true);
      else row();
    });
  });
  document.addEventListener('seam:content-updated', row);

  /* ---- In and out of sight --------------------------------------------------- */

  // A page goes out of sight after its pagehide, and must not ask for the lock
  // again then: with one, the browser does not keep it for Back.
  var left = false;
  function sight() {
    if (left) return;
    row();
    if (document.hidden) { stand(); return; }
    leave();
    looked();
    toasts();
  }
  document.addEventListener('visibilitychange', sight);
  window.addEventListener('pagehide', function () { left = true; leave(); });
  window.addEventListener('pageshow', function (event) { left = false; if (event.persisted) sight(); });
  window.SeamAttention = attention;
  attention();
  sight();
})();
