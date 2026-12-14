package protocol

import "testing"

// FuzzPacketDecode checks that no input makes Decode or the body decoders
// panic, and that a packet that decodes always has a type.
func FuzzPacketDecode(f *testing.F) {
	f.Add([]byte(`{"type":"kdeconnect.ping","id":1}`))
	f.Add([]byte(`{"type":"kdeconnect.identity","body":{"deviceId":"0123456789abcdef0123456789abcdef","deviceName":"x","tcpPort":1716}}`))
	f.Add([]byte(`{"type":"perekat.stream","body":{"stream":1,"kind":"open","service":"compute.exec"}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := Decode(data)
		if err != nil {
			return
		}
		if p.Type == "" {
			t.Fatal("Decode returned a packet without a type")
		}
		// Body decoders must be robust to whatever came with the packet.
		_, _ = p.Identity()
	})
}
