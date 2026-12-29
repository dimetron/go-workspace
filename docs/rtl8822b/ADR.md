# ADR: Radio driver

Status: accepted, 2026-12-28

## Context

The guest cannot load a kernel driver, so something in user space must drive
the RTL8822BU. The chip has no public datasheet. Linux's `rtw88` driver is the
working reference, and it is licensed "GPL-2.0 OR BSD-3-Clause".

## Decisions

**Port rtw88 to Go, under its BSD-3-Clause option.** Function by function, and
only what a station needs. Register names stay the same as in rtw88 so that the
two can be compared. See `internal/rtl8822b/LICENSE.rtw88`.

**Generate the data.** About 42,600 words of PHY tables, the power sequences
and the register constants are extracted from the C sources by
`internal/rtl8822b/gen`. It stops on anything that it does not understand. That
caught three power steps that apply only to another chip revision.

**Silent until told otherwise.** After start-up the driver writes `0xffff` to
the TX pause register, which stops every transmit queue. Only `Enable`, for one
access point, opens them, and `Disable` closes them. Scanning never transmits.

**Power limits of the strictest region.** rtw88 picks limits by country. This
driver does not know the country, so for each channel and rate it uses the
lowest limit of all regions. The range is shorter than it could be.

**Calibration by the firmware.** IQ calibration runs in the chip's firmware
after tuning, as in rtw88. Thermal tracking is not ported, so output may drift
as the adapter warms up.

**First error wins.** Register helpers record the first failure and then do
nothing, and each start-up step checks once. A sequence of 60 writes stays
readable and cannot carry on after a failure unnoticed.

**Scan on 20 MHz, connect on up to 80 MHz.** Beacons are sent on the 20 MHz
primary channel, so wider reception finds nothing more in a scan.

**The firmware chooses the rate.** The driver tells it what both sides support
and how strong the signal is. The chip builds and acknowledges aggregates itself.

**A read is always waiting.** The chip can hold 24 KiB, less than one aggregate.
Eight USB reads are queued while connected, and frames are handled apart from
them.

**Always cycle the power.** `Close` turns the chip off and `Start` turns it off
first if it is on. So a guest that was killed mid-scan does not block the next.

## Alternatives

- **Realtek's out-of-tree driver** as the reference. Larger, and GPL only.
- **A different, simpler adapter.** Not the hardware at hand.

## Consequences

- Supported: chips with two antennas and RF front end types 2, 3 and 5, as in
  rtw88. Tested: one adapter, cut D, front end 3, over USB 2.
- No beamforming, no 160 MHz, and no 40 MHz on 2.4 GHz.
- Signal strength is what the chip reports and is not calibrated.
- Receive gain is the table default. rtw88 adapts it to interference, and this
  driver does not, so weak networks may be missed.
