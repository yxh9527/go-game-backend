package v1

import (
	"net/url"
	"testing"
)

func TestBuildClientApiGameURL(t *testing.T) {
	const base = "http://8.217.56.130:10030"
	const token = "SESSION@fixture+/=&"
	for _, tc := range []struct {
		clientGameType uint32
		roomType       uint32
		path           string
	}{
		{30, 30, "/30/30/"},
		{26, 30, "/26/30/"},
		{19, 101, "/19/101/"},
		{1002, 51, "/1002/51/"},
		{4235, 9821, "/4235/9821/"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			direct, err := url.Parse(buildClientApiGameURL(base+"/", tc.clientGameType, tc.roomType, "zh", 42, token))
			if err != nil {
				t.Fatal(err)
			}
			if direct.Scheme != "http" || direct.Host != "8.217.56.130:10030" || direct.Path != tc.path {
				t.Fatalf("unexpected origin or path: %s://%s%s", direct.Scheme, direct.Host, direct.Path)
			}
			query := direct.Query()
			for key, want := range map[string]string{
				"userId": "42", "userToken": token, "openId": "42",
				"isOb": "false", "v": "2.0.1279", "language": "zh-cn",
			} {
				if got := query.Get(key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
		})
	}
}
