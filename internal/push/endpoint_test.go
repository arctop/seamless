package push

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/push/pushcfg"
)

func ppHosts(t *testing.T, entries ...string) pushcfg.Hosts {
	t.Helper()
	h, err := pushcfg.ParseHosts(entries)
	require.NoError(t, err)
	return h
}

// ppUsual is the owner's list in the tests that are not about it.
var ppUsual = []string{googlePush, "push.example.net", "push2.example.net", "bad-cert.example.net", "nowhere.example.net"}

func TestRegistrationCheck_Endpoint(t *testing.T) {
	phone := ppNewPhone(t)
	listed := ppHosts(t, googlePush, "push.example.net", "93.184.216.34", "2606:2800:220:1::1", "push.example.lan", "Push2.Example.LAN:8443", "192.168.7.5:8443", "[fd00::5]:8443", "127.0.0.1")
	long := "https://push.example.net/" + strings.Repeat("a", maxEndpoint-len("https://push.example.net/"))
	require.Len(t, long, maxEndpoint)
	for _, c := range []struct {
		kind, endpoint string
		want           error
	}{
		{KindFCM, "https://fcm.googleapis.com/fcm/send/abc:DEF-_1", nil},
		{KindFCM, "https://fcm.googleapis.com:443/wp/abc", nil},
		{KindFCM, "https://FCM.googleapis.com/wp/abc", nil},
		{KindFCM, "https://fcm.googleapis.com:8443/wp/abc", ErrHost},
		{KindFCM, "https://fcm.googleapis.com.example.net/wp/abc", ErrHost},
		{KindFCM, "https://push.example.net/abc", ErrHost},
		{KindFCM, "https://push.example.lan/abc", ErrHost}, // listed, and still not Google's
		{KindFCM, "http://fcm.googleapis.com/wp/abc", ErrEndpoint},

		{KindUnifiedPush, "https://push.example.net/up?token=abc", nil},
		{KindUnifiedPush, "https://push.example.net", nil},
		{KindUnifiedPush, "https://93.184.216.34/up", nil},
		{KindUnifiedPush, "https://[2606:2800:220:1::1]/up", nil},
		{KindUnifiedPush, long, nil},
		{KindUnifiedPush, long + "a", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net:8443/up", ErrHost},
		{KindUnifiedPush, "https://push.example.net:80/up", ErrHost},
		{KindUnifiedPush, "https://10.0.0.5/up", ErrHost},
		{KindUnifiedPush, "https://100.64.0.5/up", ErrHost},
		{KindUnifiedPush, "https://169.254.169.254/up", ErrHost},
		{KindUnifiedPush, "https://[::1]/up", ErrHost},
		{KindUnifiedPush, "https://[::ffff:127.0.0.2]/up", ErrHost},
		{KindUnifiedPush, "https://[64:ff9b::7f00:1]/up", ErrHost},

		{KindUnifiedPush, "https://push.example.lan/up", nil},
		{KindUnifiedPush, "https://push.example.lan:8443/up", ErrHost},
		{KindUnifiedPush, "https://push2.example.lan:8443/up", nil},
		{KindUnifiedPush, "https://push2.example.lan:9443/up", ErrHost},
		{KindUnifiedPush, "https://192.168.7.5:8443/up", nil},
		{KindUnifiedPush, "https://192.168.7.5/up", ErrHost},
		{KindUnifiedPush, "https://192.168.7.6:8443/up", ErrHost},
		{KindUnifiedPush, "https://[FD00::5]:8443/up", nil},
		{KindUnifiedPush, "https://127.0.0.1/up", nil},

		{KindUnifiedPush, "", ErrEndpoint},
		{KindUnifiedPush, "push.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "//push.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "https:push.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "https:///up", ErrEndpoint},
		{KindUnifiedPush, "http://push.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "file:///etc/hosts", ErrEndpoint},
		{KindUnifiedPush, "https://user:pass@push.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "https://@push.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net@push.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net:pass@push.example.net/up", ErrEndpoint},
		{KindFCM, "https://fcm.googleapis.com:pass@fcm.googleapis.com/wp/abc", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net/up#f", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net/up#", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net:/up", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net:0443/up", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net:99999/up", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net./up", ErrEndpoint},
		{KindUnifiedPush, "https://push..example.net/up", ErrEndpoint},
		{KindUnifiedPush, "https://push%2eexample.net/up", ErrEndpoint},
		{KindUnifiedPush, "HTTPS://push.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net/a b", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net/a\r\nX: y", ErrEndpoint},
		{KindUnifiedPush, "https://püsh.example.net/up", ErrEndpoint},
		{KindUnifiedPush, "https://[fe80::1%25en0]/up", ErrEndpoint},
		{KindUnifiedPush, "https://push.example.net/%zz", ErrEndpoint},

		{"", "https://push.example.net/up", ErrKind},
		{"FCM", "https://fcm.googleapis.com/wp/abc", ErrKind},
		{"apns", "https://push.example.net/up", ErrKind},
	} {
		err := phone.registration(c.kind, c.endpoint).Check(listed)
		if c.want == nil {
			require.NoError(t, err, "%s %s", c.kind, c.endpoint)
			continue
		}
		require.ErrorIs(t, err, c.want, "%s %s", c.kind, c.endpoint)
		require.Equal(t, c.want.Error(), err.Error(), "it quotes nothing")
	}
}

// Nothing is taken that the owner does not list, on the internet or off it:
// an empty list, the default, takes nothing at all.
func TestRegistrationCheck_OnlyWhatTheOwnerLists(t *testing.T) {
	phone := ppNewPhone(t)
	google := phone.registration(KindFCM, "https://fcm.googleapis.com/wp/abc")
	public := phone.registration(KindUnifiedPush, "https://push.example.net/up")
	address := phone.registration(KindUnifiedPush, "https://93.184.216.34/up")
	private := phone.registration(KindUnifiedPush, "https://10.20.0.7/up")
	port := phone.registration(KindUnifiedPush, "https://push.example.net:8443/up")
	for name, c := range map[string]struct {
		listed []string
		taken  []Registration
	}{
		"nothing listed":    {nil, nil},
		"another host":      {[]string{"push.example.lan", "10.20.0.8"}, nil},
		"google":            {[]string{googlePush}, []Registration{google}},
		"a public host":     {[]string{"push.example.net"}, []Registration{public}},
		"a public address":  {[]string{"93.184.216.34"}, []Registration{address}},
		"a private address": {[]string{"10.20.0.7"}, []Registration{private}},
		"a port":            {[]string{"push.example.net:8443"}, []Registration{port}},
	} {
		for _, r := range []Registration{google, public, address, private, port} {
			err := r.Check(ppHosts(t, c.listed...))
			if slices.Contains(c.taken, r) {
				require.NoError(t, err, "%s: %s", name, r)
				continue
			}
			require.ErrorIs(t, err, ErrHost, "%s: %s", name, r)
		}
	}
}

func TestRegistrationCheck_PhoneKeys(t *testing.T) {
	hosts := ppHosts(t, ppUsual...)
	good := ppNewPhone(t).registration(KindUnifiedPush, "https://push.example.net/up")
	require.NoError(t, good.Check(hosts))
	point, err := b64.DecodeString(good.P256dh)
	require.NoError(t, err)
	off := append([]byte(nil), point...)
	off[len(off)-1] ^= 1
	compressed := append([]byte{2 + point[64]&1}, point[1:33]...)
	hybrid := append([]byte{6 + point[64]&1}, point[1:]...)
	for name, p256dh := range map[string]string{
		"empty": "", "not base64url": strings.Repeat("+", 87), "padded": good.P256dh + "=", "a byte short": b64.EncodeToString(point[:64]),
		"not on the curve": b64.EncodeToString(off), "compressed": b64.EncodeToString(compressed), "hybrid": b64.EncodeToString(hybrid),
		"all zero": b64.EncodeToString(make([]byte, pointSize)), "infinity": b64.EncodeToString([]byte{0}),
	} {
		r := good
		r.P256dh = p256dh
		require.ErrorIs(t, r.Check(hosts), ErrPhoneKey, name)
	}
	for name, auth := range map[string]string{
		"empty": "", "a byte short": b64.EncodeToString(make([]byte, 15)), "a byte long": b64.EncodeToString(make([]byte, 17)),
		"padded": good.Auth + "==", "not base64url": strings.Repeat("/", 22), "loose last bits": strings.Repeat("A", 21) + "B",
	} {
		r := good
		r.Auth = auth
		require.ErrorIs(t, r.Check(hosts), ErrPhoneKey, name)
	}
}

// However a subscription is printed, only its host shows.
func TestSubscription_PrintsNoSecret(t *testing.T) {
	r := ppNewPhone(t).registration(KindUnifiedPush, "https://push.example.lan:8443/up/SECRETPATH?token=SECRETQUERY")
	sub := Subscription{ID: "01REG", Device: "01PHONE", Registration: r, Cursor: "01CURSOR"}
	var log strings.Builder
	slog.New(slog.NewTextHandler(&log, nil)).Info("a line", "sub", sub, "reg", r)
	slog.New(slog.NewJSONHandler(&log, nil)).Info("a line", "sub", sub, "reg", r, "subs", []Subscription{sub}, "held", struct{ Sub Subscription }{sub})
	encoded, err := json.Marshal([]any{sub, r, &sub, []Registration{r}})
	require.NoError(t, err)
	log.Write(encoded)
	for _, printed := range []string{fmt.Sprint(sub), fmt.Sprintf("%v %+v %#v %s", sub, sub, sub, sub), fmt.Sprintf("%v %+v %#v %q", r, r, r, r), log.String()} {
		require.Contains(t, printed, "push.example.lan:8443")
		for _, secret := range []string{"SECRET", r.P256dh, r.Auth} {
			require.NotContains(t, printed, secret)
		}
	}
	require.Empty(t, Registration{Endpoint: "https://%zz"}.Host())
}
