// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package relay

import (
	"encoding/binary"
	"net/netip"
)

// peerAssignedIPv4 returns the peer's single /32 IPv4 AllowedIP, if it has one.
// When Config.MapPeerIPs is enabled, clients whose local VPN adapter uses a fixed
// address (e.g. yamabiko's 10.9.0.2/24) are 1:1 NAT'd onto their own assigned /32
// inside the TUN hub, preserving full peer isolation across multi-user and
// multi-inbound deployments.
func peerAssignedIPv4(key *serverKey) (netip.Addr, bool) {
	if key == nil || len(key.allowed) != 1 {
		return netip.Addr{}, false
	}
	p := key.allowed[0]
	if !p.Addr().Is4() || p.Bits() != 32 {
		return netip.Addr{}, false
	}
	return p.Addr(), true
}

// mapPeerInboundIPv4 translates a client's IPv4 source address to the peer's
// assigned /32 address when they differ. It returns the original client source
// IP when translation occurred, or the original slice untouched when no
// translation is needed.
func mapPeerInboundIPv4(key *serverKey, pkt []byte) (out []byte, origClientIP netip.Addr, mapped bool) {
	assigned, ok := peerAssignedIPv4(key)
	if !ok {
		return pkt, netip.Addr{}, false
	}
	src, _, ok := innerIPs(pkt)
	if !ok || !src.Is4() || src == assigned || src.IsLinkLocalUnicast() || src.IsUnspecified() || src.IsMulticast() {
		return pkt, netip.Addr{}, false
	}
	rewritten, oldIP, changed := rewriteIPv4Addr(pkt, true, assigned)
	if !changed {
		return pkt, netip.Addr{}, false
	}
	return rewritten, oldIP, true
}

// rewriteIPv4Addr clones pkt and replaces its IPv4 source (isSrc=true) or
// destination (isSrc=false) address with newIP, incrementally updating the IPv4
// header checksum and TCP/UDP transport checksum (RFC 1624).
func rewriteIPv4Addr(pkt []byte, isSrc bool, newIP netip.Addr) ([]byte, netip.Addr, bool) {
	if len(pkt) < 20 || pkt[0]>>4 != 4 || !newIP.Is4() {
		return pkt, netip.Addr{}, false
	}
	ihl := int(pkt[0]&0x0f) * 4
	total := int(pkt[2])<<8 | int(pkt[3])
	if ihl < 20 || ihl > len(pkt) || total < ihl || total != len(pkt) {
		return pkt, netip.Addr{}, false
	}
	off := 16
	if isSrc {
		off = 12
	}
	oldBytes := [4]byte{pkt[off], pkt[off+1], pkt[off+2], pkt[off+3]}
	newBytes := newIP.As4()
	if oldBytes == newBytes {
		return pkt, netip.AddrFrom4(oldBytes), false
	}

	out := append([]byte(nil), pkt...)
	copy(out[off:off+4], newBytes[:])

	// Update IPv4 header checksum (bytes 10..12).
	ipSum := binary.BigEndian.Uint16(out[10:12])
	ipSum = csumReplace4(ipSum, oldBytes, newBytes)
	binary.BigEndian.PutUint16(out[10:12], ipSum)

	// Update L4 pseudo-header checksum on first/unfragmented packets.
	fragOff := binary.BigEndian.Uint16(out[6:8]) & 0x1fff
	if fragOff == 0 {
		switch out[9] {
		case 6: // TCP
			if len(out) >= ihl+18 {
				tcpSum := binary.BigEndian.Uint16(out[ihl+16 : ihl+18])
				tcpSum = csumReplace4(tcpSum, oldBytes, newBytes)
				binary.BigEndian.PutUint16(out[ihl+16:ihl+18], tcpSum)
			}
		case 17: // UDP
			if len(out) >= ihl+8 {
				udpSum := binary.BigEndian.Uint16(out[ihl+6 : ihl+8])
				if udpSum != 0 { // RFC 768: 0 means checksum disabled
					udpSum = csumReplace4(udpSum, oldBytes, newBytes)
					if udpSum == 0 {
						udpSum = 0xffff
					}
					binary.BigEndian.PutUint16(out[ihl+6:ihl+8], udpSum)
				}
			}
		}
	}
	return out, netip.AddrFrom4(oldBytes), true
}

// csumReplace4 incrementally updates a one's-complement checksum when a 4-byte
// aligned field changes from oldB to newB (RFC 1624).
func csumReplace4(csum uint16, oldB, newB [4]byte) uint16 {
	s := uint32(^csum)
	s += uint32(^binary.BigEndian.Uint16(oldB[0:2]))
	s += uint32(^binary.BigEndian.Uint16(oldB[2:4]))
	s += uint32(binary.BigEndian.Uint16(newB[0:2]))
	s += uint32(binary.BigEndian.Uint16(newB[2:4]))
	for s>>16 != 0 {
		s = (s & 0xffff) + (s >> 16)
	}
	return ^uint16(s)
}
