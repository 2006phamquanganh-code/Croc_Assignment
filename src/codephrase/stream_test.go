package codephrase

import "testing"

func TestStreamInvitationSeparation(t *testing.T) {
	code, e := GenerateStream()
	if e != nil {
		t.Fatal(e)
	}
	s, e := ParseStream(code)
	if e != nil {
		t.Fatal(e)
	}
	c, e := ParseChat(code)
	if e != nil {
		t.Fatal(e)
	}
	if s.RoomName == c.RoomName || s.PAKEPassphrase != c.PAKEPassphrase {
		t.Fatal("room separation failed")
	}
	if _, e := ParseStream("short-code"); e == nil {
		t.Fatal("weak code accepted")
	}
}
