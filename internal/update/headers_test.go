package update

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildToken(t *testing.T) {
	cases := []struct {
		name, distribution, version, want string
		release                           bool
	}{
		{"release", DistributionRelease, "0.11.3", "0.11.3", true},
		{"source build of a tag", DistributionSource, "0.11.3", "0.11.3+source", false},
		{"release stamp on a snapshot", DistributionRelease, "0.11.3-SNAPSHOT-abc1234", "0.11.3-SNAPSHOT-abc1234+source", false},
		{"dev sentinel", DistributionSource, "0.0.0-dev", "0.0.0-dev+source", false},
		{"empty version", DistributionSource, "", "0.0.0-dev+source", false},
		{"already marked", DistributionSource, "0.11.3+source", "0.11.3+source", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := BuildToken(c.distribution, c.version)
			require.Equal(t, c.want, got)
			v, ok := ParseBuild(got)
			require.Equal(t, c.release, ok)
			if c.release {
				require.Equal(t, c.version, v.String())
			}
		})
	}
}

func TestParseBuild_RefusesAnythingButARelease(t *testing.T) {
	for _, s := range []string{"", " ", "v0.11.3", "0.11", "0.11.3+abc1234", "0.11.3-rc1", "latest", "0.11.3 0.11.4"} {
		_, ok := ParseBuild(s)
		require.False(t, ok, "%q", s)
	}
	v, ok := ParseBuild(" 0.11.3 ")
	require.True(t, ok)
	require.Equal(t, "0.11.3", v.String())
}
