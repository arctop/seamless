package console

import _ "embed" // keys.js and rows.js

// keysJS is the console's key registry: one listener, the scope stack (Esc
// closes the top scope alone), and what the ? sheet and the palette's
// Actions are drawn from.
//
//go:embed static/keys.js
var keysJS []byte

// rowsJS is the row model every list shares (data-rows, data-row: the row
// keys, the focus kept across a refresh) and the copied-id marks of work
// rows.
//
//go:embed static/rows.js
var rowsJS []byte
