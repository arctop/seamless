package devices

// What callers who share one source address can do to each other (a proxy that
// ends TLS and dials the daemon, a NAT, loopback), and what a phone's row must
// say before it is taken for a paired phone.

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

// Nobody who shares the phone's address keeps it from a session: not by
// failing to open one over and over, not by drawing tickets.
func TestPhone_ASharedAddressNeverKeepsAPairedPhoneOut(t *testing.T) {
	f := pairPhNewFixture(t)
	owner, peer := pairPhAddr("192.0.2.10:40000"), pairPhAddr("192.0.2.10:51111")
	p, phone := f.paired(t, "phone-one", owner)
	junk := map[string]any{"device": "01ARZ3NDEKTSV4RRFFQ69G5FAV", "ticket": "v1.0.AAAAAAAAAAAAAAAAAAAAAA", "leaf": f.leaf, "sig": "AA"}
	last := 0
	for range maxFailedOpenPerSource + 5 {
		last, _, _ = f.call(t, http.MethodPost, PhoneSessionPath, junk, peer)
	}
	require.Equal(t, http.StatusTooManyRequests, last, "the address is past its limit")
	require.NotEmpty(t, f.session(t, p, phone.ID, owner), "the phone's own open verifies, and is served")

	// A forged signature on that phone is told the limit, and nothing else.
	forged := pairPhNewPhone(t, "phone-forged")
	status, out, _ := f.call(t, http.MethodPost, PhoneSessionPath, f.openBody(t, forged, phone.ID, f.leaf, peer), peer)
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Equal(t, RefusedLimit, out["reason"])
}

// A row is a paired phone's only when the terminal step paired it and its
// approver key is enrolled. An earlier release run on this database can leave
// an active row without either, and such a phone is told it is revoked.
func TestPhone_AnActiveRowIsNotEnough(t *testing.T) {
	for name, spoil := range map[string]string{
		"approved by a passkey":      `UPDATE devices SET approved_by = 'passkey' WHERE id = ?`,
		"its approver key was reset": `DELETE FROM approver_credentials WHERE device_id = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			f := pairPhNewFixture(t)
			p, phone := f.paired(t, "phone-one")
			token := f.session(t, p, phone.ID)
			_, err := f.db.ExecContext(context.Background(), spoil, phone.ID)
			require.NoError(t, err)
			status, out, _ := f.call(t, http.MethodPost, PhoneSessionPath, f.openBody(t, p, phone.ID, f.leaf))
			require.Equal(t, http.StatusForbidden, status)
			require.Equal(t, store.DeviceRevoked, out["reason"])
			if name == "approved by a passkey" {
				status, _, _ = f.call(t, http.MethodGet, OwnerAPIPrefix+"/home", nil, pairPhToken(token))
				require.Equal(t, http.StatusUnauthorized, status, "a session it held ends as well")
			}
		})
	}
}

// Accepted pairings are on the record as one event a minute with a count:
// anybody who reaches the listener can post them in a loop.
func TestPhone_WaitingPhonesAreRecordedCoalesced(t *testing.T) {
	f := pairPhNewFixture(t)
	for i := range 20 {
		f.pair(t, pairPhNewPhone(t, fmt.Sprintf("phone-%d", i)), pairPhAddr(fmt.Sprintf("[2001:db8:0:%x::1]:4000", i+1)))
	}
	require.Len(t, f.eventsOf(t, EventPending), 1)
	f.pairAdvance(refusedEvery)
	f.pair(t, pairPhNewPhone(t, "phone-last"), pairPhAddr("[2001:db8:0:99::1]:4000"))
	got := f.eventsOf(t, EventPending)
	require.Len(t, got, 2)
	require.Equal(t, map[string]any{"kind": KindPhone, "count": float64(20)}, got[1].Payload, "nineteen in between, and this one")
}
