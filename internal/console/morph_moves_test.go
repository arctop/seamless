package console

import (
	"testing"
)

// The server may draw a keyed element under another parent than before: a
// plan's step moves from the Next column to the Now column when its blocker
// closes. The morph then moves the element itself. Built again it lost the
// answer being typed in it, its open details, the dossier it had loaded and
// the focus. The gate runs no browser, so the structure is pinned here; the
// behavior was checked rendered, over made-up trees and on a plan's page.

// What may move is settled before a patch writes anything: elements of the
// region alone, never one of a part a script keeps, and only an id that
// stands once on each side. Each is handed out once.
func TestMorphMoves_OnlyWhatStandsOnceInTheRegion(t *testing.T) {
	nav := string(navigationJS)
	lvInOrder(t, lvBody(t, nav, "function once(root) {"),
		"root.querySelectorAll('[id]:not([id=\"\"])')",
		"seen[key] = key in seen || el.matches(MARKED) ? null : el;")
	lvInOrder(t, lvBody(t, nav, "function survey(from, to) {"),
		"var there = once(to);",
		"var here = once(from);",
		"if (here[key] && there[key] && !here[key].parentNode.closest('[data-live-skip]')) moving[key] = here[key];")
	lvInOrder(t, lvBody(t, nav, "function take(key) {"), "var el = moving[key];", "delete moving[key];", "parked.delete(el);", "return el;")
	lvInOrder(t, lvBody(t, nav, "function patchPage(doc, source, build) {"),
		"survey(currentMain, freshMain);", "morphNode(currentMain, freshMain);",
		"} catch (error) {", "settle();", "throw stale(error)", // a patch that stops part way leaves nothing behind
		"settle();", "syncNav(currentNav, freshNav);")
	lvInOrder(t, lvBody(t, nav, "function morph(from, to) {"), "survey(from, to);", "morphNode(from, to);", "settle();")
}

// A keyed child the answer has elsewhere is moved to where it is drawn, in a
// parent the page has and in one built new alike; what goes stays in place
// while something in it is still to be asked for, and is removed at the end.
func TestMorphMoves_AnElementGoesToItsNewParent(t *testing.T) {
	nav := string(navigationJS)
	lvInOrder(t, lvBody(t, nav, "function morphChildren(from, to) {"),
		"var match = key && (keyed[key] || take(key));",
		"else move(from, match, oldChild);",
		"morphNode(match, newChild);",
		"build(from, newChild, oldChild);",
		"while (oldChild) drop(step());")
	lvInOrder(t, lvBody(t, nav, "function build(parent, node, before) {"),
		"parent.insertBefore(inserted(node), before)",
		"copy.contains(el) && take(keyOf(el))",
		"move(el.parentNode, own, el);", "el.remove();", "morphNode(own, drawn[i]);")
	lvInOrder(t, lvBody(t, nav, "function drop(node) {"), "return node.contains(moving[key]);", "parked.add(node);", "else node.remove();")
	lvInOrder(t, lvBody(t, nav, "function settle() {"), "node.remove();", "parked.clear();", "moving = {};", "refocus();")
}

// A row that goes takes no other row with it: vanished keyed rows, and the
// blank text they leave before a match, are gone before the rows after them
// are placed, so none of those moves. A row that does move keeps the focus
// and the selection in its field, by moveBefore or by settle.
func TestMorphMoves_ARowThatGoesMovesNoOther(t *testing.T) {
	nav := string(navigationJS)
	lvInOrder(t, lvBody(t, nav, "function morphChildren(from, to) {"),
		"if (key && stays[key]) keyed[key] = child;",
		"else if (key) drop(child);",
		"var oldChild = unparked(from.firstChild);",
		"while (oldChild && oldChild.nodeType === 3 && !oldChild.nodeValue.trim()) step().remove();",
		"if (match === oldChild) step();")
	lvInOrder(t, lvBody(t, nav, "function move(parent, el, before) {"),
		"if (parent.moveBefore) parent.moveBefore(el, before);", "else parent.insertBefore(el, before);")
	lvInOrder(t, lvBody(t, nav, "refocus = function () {"),
		"if (!el || !el.isConnected || el === document.activeElement) return;",
		"el.focus({ preventScroll: true });",
		"el.setSelectionRange(start, end);")
}
