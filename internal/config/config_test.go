package config

import "testing"

func TestOrigin(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		dev  bool
		want string
	}{
		{"https://Watch.Test", false, "https://watch.test:443"},
		{"https://watch.test:8443", false, "https://watch.test:8443"},
		{"https://watch.test/", false, ""},
		{"https://user@watch.test", false, ""},
		{"https://watch.test:70000", false, ""},
		{"https://watch.test?x=1", false, ""},
		{"http://localhost", false, ""},
		{"http://localhost:8080", true, "http://localhost:8080"},
		{"http://[::1]", true, "http://[::1]:80"},
		{"http://192.168.1.10:8080", true, "http://192.168.1.10:8080"},
		{"http://example.org", true, ""},
	} {
		if got := Origin(tc.raw, tc.dev); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestResourceLimits(t *testing.T) {
	t.Setenv("PUBLIC_ORIGIN", "https://watch.test")
	t.Setenv("DEV_INSECURE_COOKIE", "false")
	for name, value := range map[string]string{"MAX_IMAGE_QUEUE": "-1", "MAX_TRANSCODE_JOBS": "3", "DIRECT_STREAM_IDLE_TIMEOUT": "0s", "PLAYBACK_METADATA_MAX_MB": "65", "MEDIA_MAX_INPUT_MB": "257"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			if _, err := Load(); err == nil {
				t.Fatal("accepted invalid resource limit")
			}
		})
	}
}
