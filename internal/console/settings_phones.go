package console

// Settings > Features' row for phones (features.Phones). The registry does
// not list phones, and this row has no switch: phones are a new way in at the
// network edge, so the daemon's config file or environment alone turns them
// on, and the features form refuses a field that names them. The row says
// that the feature exists, how it stands, and where it is turned on.

// The states a phonesRow is in.
const (
	phonesOn      = "on"
	phonesOff     = "off"
	phonesStopped = "stopped" // the config asks for phones, and they did not start
)

// phonesIcon is the row's glyph: every decision on a phone takes a finger.
const phonesIcon = "fingerprint"

// phonesGuide is the page that says what phones do and how to turn them on.
const phonesGuide = helpPath + "/guides/your-phone"

// phonesRow is the phones feature as Settings > Features shows it.
type phonesRow struct {
	State string `json:"state"`
	// Why says why phones the config asks for did not start.
	Why string `json:"why,omitempty"`
	// Badge, Note, Link and Href are the row's words.
	Badge string `json:"-"`
	Note  string `json:"-"`
	Link  string `json:"-"`
	Href  string `json:"-"`
	Icon  string `json:"-"`
}

// phonesRowFor is the row of this daemon: asked is features.phones as the
// file and the environment have it, whyOff why it did not start all the same.
func phonesRowFor(asked bool, whyOff string) phonesRow {
	row := phonesRow{Icon: phonesIcon, Href: phonesGuide}
	switch {
	case asked && whyOff == "":
		row.State, row.Badge = phonesOn, "On"
		row.Note = "Turned on in the server's config file or its environment, and only turned off there."
		row.Link, row.Href = "Open Devices", devicesPath
	case asked:
		row.State, row.Badge, row.Why = phonesStopped, "Did not start", whyOff
		row.Note = "The server's config file or its environment asks for it, but it did not start: " + whyOff + "."
		row.Link = "How to set it up"
	default:
		row.State, row.Badge = phonesOff, "Off"
		row.Note = "It has no switch here: it lets phones reach this server, so only the server's config file or its environment turns it on."
		row.Link = "How to turn it on"
	}
	return row
}
