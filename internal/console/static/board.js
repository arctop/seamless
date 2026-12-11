/* The Board's chat (templates/board.html). Three things the server cannot do:

   - Keep the chat at its newest message. The chat reads oldest at the top, so
     it opens scrolled to the bottom; while you stay there, a live refresh that
     adds messages keeps you there. Scrolled up to read, you stay put, and a
     "New messages" button counts what arrived and takes you down.
   - Say what is new since you last looked: this browser keeps the newest
     message it showed you (localStorage, nothing on the server), marks the
     messages past it, draws a divider before the first, and counts them in
     the glance.
   - All of it again after a live refresh: the morph keeps only what the server
     drew, so marks and the divider are drawn anew on seam:content-updated.

   Nothing here changes data, and no state lives only in an attribute the
   morph could strip. */
(function () {
  'use strict';
  var KEY = 'seamless-board-seen';
  var NEAR = 48; // px from the bottom that still counts as "at the newest"
  var seenAtLoad = null; // the mark this page started from, fixed for its life
  var pinned = true; // the reader is at the newest message
  var lastView = ''; // the conversation and filters the chat last showed
  var lastNewest = 0; // the newest seq the chat last showed

  function page() { return document.querySelector('[data-board]'); }
  function scroller() { return document.querySelector('[data-bd-scroll]'); }
  function readSeen() {
    try { var v = parseInt(localStorage.getItem(KEY), 10); return isNaN(v) ? 0 : v; } catch (e) { return 0; }
  }
  function writeSeen(v) {
    try { if (v > readSeen()) localStorage.setItem(KEY, String(v)); } catch (e) {}
  }
  function newestOnPage() {
    var p = page();
    return p ? parseInt(p.getAttribute('data-board-newest'), 10) || 0 : 0;
  }
  function atBottom(el) { return el.scrollHeight - el.scrollTop - el.clientHeight <= NEAR; }
  function toBottom(el) { el.scrollTop = el.scrollHeight; }
  function maxSeq() {
    var max = 0;
    document.querySelectorAll('.bd-thread [data-seq]').forEach(function (li) {
      max = Math.max(max, parseInt(li.getAttribute('data-seq'), 10) || 0);
    });
    return max;
  }

  // The new-since-your-last-look marks: every message past the mark this page
  // started from, a divider before the first, and the glance's count.
  function markUnseen() {
    var old = document.querySelector('.bd-unseen-rule');
    if (old) old.remove();
    var tile = document.querySelector('[data-bd-new]');
    if (!seenAtLoad) { if (tile) tile.hidden = true; return; }
    var first = null, n = 0;
    document.querySelectorAll('.bd-thread [data-seq]').forEach(function (li) {
      var seq = parseInt(li.getAttribute('data-seq'), 10) || 0;
      var unseen = seq > seenAtLoad;
      li.classList.toggle('is-unseen', unseen);
      if (unseen) { n++; if (!first) first = li; }
    });
    if (first) {
      var rule = document.createElement('li');
      rule.className = 'bd-unseen-rule';
      rule.setAttribute('aria-label', 'New since you last looked');
      rule.innerHTML = '<span>New since you last looked</span>';
      first.parentNode.insertBefore(rule, first);
    }
    if (tile) {
      tile.hidden = n === 0;
      var count = tile.querySelector('[data-bd-new-count]');
      if (count) count.textContent = String(n);
    }
  }

  function viewKey() {
    var chat = document.querySelector('[data-bd-chat]');
    return location.pathname + location.search + '|' + (chat ? chat.getAttribute('data-bd-chat') : '');
  }

  function jumpButton() { return document.querySelector('[data-bd-jump]'); }
  function showJump(n) {
    var b = jumpButton();
    if (!b) return;
    if (n <= 0) { b.hidden = true; return; }
    b.hidden = false;
    var t = b.querySelector('[data-bd-jump-text]');
    if (t) t.textContent = n === 1 ? '1 new message' : n + ' new messages';
  }

  // settle runs on load and after every refresh of the page's content.
  function settle(first) {
    var el = scroller();
    if (!el) return;
    var key = viewKey();
    var newest = maxSeq();
    // The marks first: the divider adds height, and the chat must end at
    // its newest message after it.
    markUnseen();
    if (first || key !== lastView) {
      // A conversation opened (or the page did): start at its newest message,
      // unless the address names one to read.
      var target = location.hash && location.hash.indexOf('#board-') === 0 ? document.getElementById(location.hash.slice(1)) : null;
      if (target && el.contains(target)) {
        target.scrollIntoView({ block: 'center' });
        pinned = atBottom(el);
      } else {
        toBottom(el);
        pinned = true;
      }
      showJump(0);
    } else if (newest > lastNewest) {
      if (pinned) { toBottom(el); showJump(0); } else {
        var n = 0;
        document.querySelectorAll('.bd-thread [data-seq]').forEach(function (li) {
          if ((parseInt(li.getAttribute('data-seq'), 10) || 0) > lastNewest) n++;
        });
        showJump(n);
      }
    }
    lastView = key;
    lastNewest = Math.max(lastNewest, newest);
  }

  function wire() {
    var el = scroller();
    if (el && !el.hasAttribute('data-bd-wired')) {
      el.setAttribute('data-bd-wired', '');
      el.addEventListener('scroll', function () {
        pinned = atBottom(el);
        if (pinned) showJump(0);
      }, { passive: true });
    }
  }

  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-bd-jump]');
    if (!b) return;
    var el = scroller();
    if (el) { el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' }); pinned = true; }
    showJump(0);
  });

  // The mark moves forward once you have seen the page: when you leave it or
  // hide it. A page left open keeps marking what arrived since it opened.
  function remember() { writeSeen(newestOnPage()); }
  window.addEventListener('pagehide', remember);
  document.addEventListener('visibilitychange', function () { if (document.hidden) remember(); });

  function start() {
    if (!page()) return;
    seenAtLoad = readSeen();
    wire();
    settle(true);
  }
  document.addEventListener('seam:content-updated', function () {
    if (!page()) return;
    wire();
    // The morph keeps the scroller's node, so its scrollTop and the pinned
    // flag still hold here.
    settle(false);
  });
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start); else start();
})();
