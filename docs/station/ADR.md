# ADR: Station

Status: accepted, 2026-12-28

## Context

Joining a network needs what cfg80211, mac80211 and wpa_supplicant do on Linux.
The guest kernel has none of it, and wpa_supplicant needs a kernel driver.

## Decisions

**A small station of our own.** `internal/station` authenticates, associates,
answers the key handshake and converts between Ethernet and WiFi frames.
`internal/wpa` has the keys and CCMP. Both are plain Go that knows nothing of
USB or Linux, so the tests join a simulated access point.

**802.11ac with aggregation, and what is below it.** The first version spoke only
802.11a/g and reached 1.9 MB/s. With 802.11ac at 80 MHz, two streams, block
acknowledgements in both directions and combined packets, the same adapter and
access point gave 9 to 18 MB/s. The spread is large, and its cause is not yet known.

**A window puts frames back in order** (up to 64). It gives up on a missing one
after 60 ms. Combined packets that begin like an unencrypted one are dropped, as
that is how the FragAttacks inject data (CVE-2020-24588).

**WPA2-Personal with AES, and open networks.** Anything else is refused before
anything is sent, with a message that says why.

**Encryption in software.** At these speeds it is not the limit. The chip's key
storage would be more driver code.

**The network must be the one that was scanned.** The security settings in the
handshake are compared with the beacon, so a forged beacon cannot make the
station accept less. Replayed frames and repeated handshake messages do not
reset keys (the KRACK attacks). Unencrypted disconnect requests are ignored
when the network protects management frames.

## Consequences

- Tested against published IEEE and RFC vectors, and on air with one WPA2
  access point on channel 44. Open networks and 2.4 GHz were only simulated.
- This is new security code that nobody else has reviewed. Prefer HTTPS and
  SSH inside it, as on any WiFi.
