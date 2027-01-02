package browserproxy

import "testing"

func TestIsServerSideAddress(t *testing.T) {
	yes := []string{
		"http://localhost:3000/",
		"http://localhost/",
		"http://foo.localhost/",
		"http://127.0.0.1:8080/x",
		"http://127.5.5.5/",
		"http://[::1]:3000/",
		"http://10.0.0.5/",
		"http://172.16.0.1/",
		"http://172.31.255.255/",
		"http://192.168.1.10/",
		"http://169.254.169.254/latest/",
		"http://[fd00::1]/",
		"http://intranet/",
		"http://mybox:8080/",
	}
	for _, u := range yes {
		if !IsServerSideAddress(u) {
			t.Errorf("%q should be treated as a server-side address", u)
		}
	}
	no := []string{
		"https://example.com/",
		"https://www.google.com/search?q=x",
		"http://8.8.8.8/",
		"http://172.32.0.1/",
		"http://192.169.1.1/",
		"http://[2001:db8::1]/",
		"",
		"not a url",
		"http://localhost.evil.com/",
	}
	for _, u := range no {
		if IsServerSideAddress(u) {
			t.Errorf("%q should NOT be treated as a server-side address", u)
		}
	}
}
