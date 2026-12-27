package hooks

import "net/http"

// registerSettled mounts h's routes on mux, each call answered only once what
// it records behind its answer is written (Config.RecordsFirst): a test then
// reads the store right after the call. A test of what an answer waits for
// registers h itself.
func registerSettled(h *Handler, mux *http.ServeMux) {
	h.recordsFirst = true
	h.Register(mux)
}
