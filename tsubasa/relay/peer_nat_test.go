// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package relay

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func fullChecksum(data []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func l4Checksum(pkt []byte, proto byte) uint16 {
	ihl := int(pkt[0]&0x0f) * 4
	l4 := pkt[ihl:]
	pseudo := make([]byte, 12+len(l4))
	copy(pseudo[0:4], pkt[12:16])
	copy(pseudo[4:8], pkt[16:20])
	pseudo[9] = proto
	binary.BigEndian.PutUint16(pseudo[10:12], uint16(len(l4)))
	copy(pseudo[12:], l4)
	if proto == 6 {
		pseudo[12+16], pseudo[12+17] = 0, 0
	} else if proto == 17 {
		pseudo[12+6], pseudo[12+7] = 0, 0
	}
	return fullChecksum(pseudo)
}

func makeIPv4Packet(proto byte, src, dst string, l4 []byte) []byte {
	pkt := make([]byte, 20+len(l4))
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 64
	pkt[9] = proto
	s := netip.MustParseAddr(src).As4()
	d := netip.MustParseAddr(dst).As4()
	copy(pkt[12:16], s[:])
	copy(pkt[16:20], d[:])
	copy(pkt[20:], l4)
	binary.BigEndian.PutUint16(pkt[10:12], fullChecksum(pkt[:20]))
	if proto == 6 && len(l4) >= 20 {
		binary.BigEndian.PutUint16(pkt[20+16:20+18], l4Checksum(pkt, 6))
	} else if proto == 17 && len(l4) >= 8 {
		binary.BigEndian.PutUint16(pkt[20+6:20+8], l4Checksum(pkt, 17))
	}
	return pkt
}

func TestRewriteIPv4AddrTCPAndUDPChecksums(t *testing.T) {
	// TCP packet
	tcpHdr := make([]byte, 24)
	binary.BigEndian.PutUint16(tcpHdr[0:2], 51234)
	binary.BigEndian.PutUint16(tcpHdr[2:4], 443)
	tcpHdr[12] = 0x50
	copy(tcpHdr[20:], []byte("ping"))
	origTCP := makeIPv4Packet(6, "10.9.0.2", "1.1.1.1", tcpHdr)

	rewritten, oldIP, changed := rewriteIPv4Addr(origTCP, true, netip.MustParseAddr("10.9.1.2"))
	if !changed || oldIP != netip.MustParseAddr("10.9.0.2") {
		t.Fatalf("expected src rewrite, changed=%v oldIP=%v", changed, oldIP)
	}
	if fullChecksum(rewritten[:20]) != 0 {
		t.Fatalf("invalid IPv4 header checksum after src rewrite: %#x", fullChecksum(rewritten[:20]))
	}
	if got, want := binary.BigEndian.Uint16(rewritten[36:38]), l4Checksum(rewritten, 6); got != want {
		t.Fatalf("TCP checksum mismatch: got %#x want %#x", got, want)
	}

	// Reverse dst rewrite (reply path)
	reply := makeIPv4Packet(6, "1.1.1.1", "10.9.1.2", tcpHdr)
	back, _, changed := rewriteIPv4Addr(reply, false, netip.MustParseAddr("10.9.0.2"))
	if !changed {
		t.Fatal("expected dst rewrite")
	}
	if fullChecksum(back[:20]) != 0 {
		t.Fatalf("invalid IPv4 header checksum after dst rewrite")
	}
	if got, want := binary.BigEndian.Uint16(back[36:38]), l4Checksum(back, 6); got != want {
		t.Fatalf("reply TCP checksum mismatch: got %#x want %#x", got, want)
	}

	// UDP DNS packet
	udp := make([]byte, 16)
	binary.BigEndian.PutUint16(udp[0:2], 40000)
	binary.BigEndian.PutUint16(udp[2:4], 53)
	binary.BigEndian.PutUint16(udp[4:6], uint16(len(udp)))
	copy(udp[8:], []byte("dnsquery"))
	origUDP := makeIPv4Packet(17, "10.9.0.2", "8.8.8.8", udp)

	key := &serverKey{name: "p0", allowed: []netip.Prefix{netip.MustParsePrefix("10.9.1.2/32")}}
	mappedUDP, origClient, ok := mapPeerInboundIPv4(key, origUDP)
	if !ok || origClient != netip.MustParseAddr("10.9.0.2") {
		t.Fatalf("mapPeerInboundIPv4 failed: ok=%v orig=%v", ok, origClient)
	}
	src, _, _ := innerIPs(mappedUDP)
	if src != netip.MustParseAddr("10.9.1.2") {
		t.Fatalf("expected mapped src 10.9.1.2, got %v", src)
	}
	if fullChecksum(mappedUDP[:20]) != 0 {
		t.Fatalf("invalid IPv4 header checksum on mapped UDP")
	}
	if got, want := binary.BigEndian.Uint16(mappedUDP[26:28]), l4Checksum(mappedUDP, 17); got != want {
		t.Fatalf("UDP checksum mismatch: got %#x want %#x", got, want)
	}

	// Already matching IP should be a zero-work no-op
	sameUDP := makeIPv4Packet(17, "10.9.1.2", "8.8.8.8", udp)
	if _, _, ok := mapPeerInboundIPv4(key, sameUDP); ok {
		t.Fatal("expected no-op when client IP already matches assigned peer IP")
	}
}
