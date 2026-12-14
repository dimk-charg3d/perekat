package protocol

import "testing"

var benchPacket = []byte(`{"type":"perekat.stream","id":12,"body":{"stream":7,"kind":"data","seq":12,"data":"aGVsbG8gd29ybGQ="}}`)

func BenchmarkDecode(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Decode(benchPacket); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNew(b *testing.B) {
	body := map[string]any{"stream": 7, "kind": "data", "seq": 12, "data": []byte("hello world")}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := New("perekat.stream", body); err != nil {
			b.Fatal(err)
		}
	}
}
