package console

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

func rwHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// rwPair pairs a computer of name that the phone approved.
func rwPair(t *testing.T, db *sql.DB, name string, phone store.Phone) store.Device {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	code, _, err := store.MintPairingCode(ctx, db, store.DeviceByConsole, now)
	require.NoError(t, err)
	d, err := store.PairDevice(ctx, db, code, store.NewDevice{Kind: store.DeviceRelayKind, Name: name, PublicKey: []byte(name),
		Fingerprint: store.ApproverKeyFingerprint([]byte(name)), KeyHash: rwHash("key:" + name), SecretHash: rwHash("secret:" + name),
		Pending: true}, now)
	require.NoError(t, err)
	cred, err := store.PhoneApprover(ctx, db, phone.ID)
	require.NoError(t, err)
	d, err = store.ApproveDeviceByPhone(ctx, db, d.ID, d.Fingerprint, cred.ID, phone.ID, now)
	require.NoError(t, err)
	return d
}

// The row of a phone names the computers it approved, each with its day and a
// tick, and its one button revokes the phone and what is ticked. A phone that
// ended with some left, by its own hand too, goes on offering those.
func TestDevicesPhones_ARevocationTakesTheComputersItApproved(t *testing.T) {
	db, pairing, _, mux := pairPhConsole(t, true, nil)
	ctx := context.Background()
	_, code := pairPhAsk(t, db, pairing, "phone-one", "203.0.113.7")
	phone := pairPhApprove(t, db, code)
	_, code = pairPhAsk(t, db, pairing, "phone-two", "203.0.113.8")
	other := pairPhApprove(t, db, code)
	row := func(id string) string {
		t.Helper()
		body := getPeek(t, mux, "/console/settings?s=devices").Body.String()
		got := regexp.MustCompile(`(?s)<li class="access-item" data-device="` + id + `".*?</li>`).FindString(body)
		require.NotEmpty(t, got)
		return got
	}
	require.NotContains(t, row(phone.ID), "phone-approved", "it approved none")

	laptop, desk := rwPair(t, db, "example-laptop", phone), rwPair(t, db, "example-desk", phone)
	others := rwPair(t, db, "example-other", other)
	got := row(phone.ID)
	require.Contains(t, got, "This phone approved 2 computers that are still paired.")
	for _, d := range []store.Device{laptop, desk} {
		require.Contains(t, got, `<input type="checkbox" name="with" value="`+d.ID+`" checked> <strong>`+d.Name+
			`</strong> <small>Relay, paired <time`)
	}
	require.NotContains(t, got, others.ID)
	require.Contains(t, row(laptop.ID), "by your approval on the phone phone-one")

	// A computer that is not this phone's: nothing is revoked.
	rr := devicePost(t, mux, "/console/devices/"+phone.ID+"/revoke", url.Values{"with": {laptop.ID, others.ID}}, true)
	require.Equal(t, http.StatusConflict, rr.Code)
	status := func(id string) string {
		t.Helper()
		d, err := store.DeviceByID(ctx, db, id)
		require.NoError(t, err)
		return d.Status
	}
	require.Equal(t, store.DeviceActive, status(phone.ID))

	rr = devicePost(t, mux, "/console/devices/"+phone.ID+"/revoke", url.Values{"with": {laptop.ID}}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), url.QueryEscape("Revoked with it, since it had approved them: example-laptop. "+
		"Still paired, though it approved them: example-desk."))
	require.Equal(t, [4]string{store.DeviceRevoked, store.DeviceRevoked, store.DeviceActive, store.DeviceActive},
		[4]string{status(phone.ID), status(laptop.ID), status(desk.ID), status(others.ID)})

	// The one that was kept stays on the ended phone's row.
	got = row(phone.ID)
	require.Contains(t, got, `data-phone="ended"`)
	require.Contains(t, got, "This phone approved a computer that is still paired.")
	require.Contains(t, got, "Revoke the ticked computers")
	require.NotContains(t, got, laptop.ID)
	rr = devicePost(t, mux, "/console/devices/"+phone.ID+"/revoke", url.Values{"with": {desk.ID}}, true)
	require.Equal(t, http.StatusOK, rr.Code)
	var answer struct {
		ID   string
		With []struct{ ID string } `json:"revoked_with"`
		Left []struct{ ID string } `json:"still_paired"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer))
	require.Equal(t, phone.ID, answer.ID)
	require.Len(t, answer.With, 1)
	require.Equal(t, desk.ID, answer.With[0].ID)
	require.Empty(t, answer.Left)
	require.NotContains(t, row(phone.ID), "<form", "nothing is left to revoke")

	// A phone that unpaired itself took its key along, and what it let in shows.
	_, err := store.RevokeDevice(ctx, db, other.ID, store.DeviceByPhone, time.Now())
	require.NoError(t, err)
	got = row(other.ID)
	require.Contains(t, got, "from the phone")
	require.Contains(t, got, `value="`+others.ID+`" checked`)
}
