package ffccollect

import (
	"bytes"
	"net"
	"testing"
)

// buildMMDB writes a tiny IPv4 database (record size 24): prefix -> country code.
func buildMMDB(t *testing.T, prefix net.IP, bitsLen int, cc string) []byte {
	t.Helper()
	str := func(s string) []byte { return append([]byte{byte(2<<5 | len(s))}, s...) }
	data := []byte{7<<5 | 1}
	data = append(data, str("country")...)
	data = append(data, 7<<5|1)
	data = append(data, str("iso_code")...)
	data = append(data, str(cc)...)
	nodes := bitsLen
	notFound := nodes
	dataPtr := nodes + 16 + 0
	tree := make([]byte, 0, nodes*6)
	rec := func(v int) []byte { return []byte{byte(v >> 16), byte(v >> 8), byte(v)} }
	ip := prefix.To4()
	for i := 0; i < nodes; i++ {
		bit := int(ip[i/8]>>(7-uint(i%8))) & 1
		next := i + 1
		if i == nodes-1 {
			next = dataPtr
		}
		left, right := notFound, notFound
		if bit == 0 {
			left = next
		} else {
			right = next
		}
		tree = append(tree, rec(left)...)
		tree = append(tree, rec(right)...)
	}
	var b bytes.Buffer
	b.Write(tree)
	b.Write(make([]byte, 16))
	b.Write(data)
	b.Write(mmdbMarker)
	b.WriteByte(7<<5 | 3)
	b.Write(str("node_count"))
	b.Write([]byte{6<<5 | 2, byte(nodes >> 8), byte(nodes)})
	b.Write(str("record_size"))
	b.Write([]byte{5<<5 | 1, 24})
	b.Write(str("ip_version"))
	b.Write([]byte{5<<5 | 1, 4})
	return b.Bytes()
}

func TestMMDBCountry(t *testing.T) {
	db, err := ParseMMDB(buildMMDB(t, net.IPv4(66, 0, 0, 0), 8, "US"))
	if err != nil {
		t.Fatal(err)
	}
	if got := db.Country(net.ParseIP("66.42.113.101")); got != "US" {
		t.Fatal(got)
	}
	if got := db.Country(net.ParseIP("67.1.2.3")); got != "" {
		t.Fatal("outside the prefix:", got)
	}
	if got := db.Country(net.ParseIP("2001:db8::1")); got != "" {
		t.Fatal("v6 in a v4 db:", got)
	}
	if _, err := ParseMMDB([]byte("not a database")); err == nil {
		t.Fatal("garbage accepted")
	}
	// Truncated data never panics.
	full := buildMMDB(t, net.IPv4(66, 0, 0, 0), 8, "US")
	for cut := 1; cut < len(full); cut += 3 {
		if db, err := ParseMMDB(full[:cut]); err == nil {
			db.Country(net.ParseIP("66.1.1.1"))
		}
	}
}
