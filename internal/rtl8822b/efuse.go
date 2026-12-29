package rtl8822b

import "fmt"

const (
	efusePhysical = 1024
	efuseLogical  = 768
	efuseProtect  = 96

	efusePower = 0x10 // 42 bytes for each antenna path
	efuseXtal  = 0xb9
	efuseRFE   = 0xca
	efuseMAC   = 0x107
)

// decodeEfuse expands the packed one-time-programmable memory into the
// logical map. Bytes that were never written read as 0xff.
func decodeEfuse(phys []byte) ([]byte, error) {
	out := make([]byte, efuseLogical)
	for i := range out {
		out[i] = 0xff
	}
	limit := len(phys) - efuseProtect
	for p := 0; p+1 < limit; {
		h1, h2 := int(phys[p]), int(phys[p+1])
		if h1 == 0xff || h1&0x1f == 0xf && h2 == 0xff {
			break
		}
		var block, skip int
		if h1&0x1f == 0xf {
			block, skip = h2&0xf0>>1|h1>>5&7, h2&0xf
			p += 2
		} else {
			block, skip = h1>>4, h1&0xf
			p++
		}
		for w := range 4 {
			if skip&(1<<w) != 0 {
				continue
			}
			l := block<<3 + w<<1
			if p+1 >= limit || l+1 >= len(out) {
				return nil, fmt.Errorf("corrupt efuse at %#x", p)
			}
			out[l], out[l+1] = phys[p], phys[p+1]
			p += 2
		}
	}
	return out, nil
}

func (c *Chip) readEfuse() error {
	c.write8(REG_EFUSE_ACCESS, EFUSE_ACCESS_ON)
	c.set16(REG_SYS_FUNC_EN, BIT_FEN_ELDR)
	c.set16(REG_SYS_CLKR, BIT_LOADER_CLK_EN|BIT_ANA8M)
	c.mask32(REG_LDO_EFUSE_CTRL, BIT_MASK_EFUSE_BANK_SEL, 0)
	c.clr8(REG_LDO_EFUSE_CTRL+3, BIT_LDO25_EN)
	phys := make([]byte, efusePhysical)
	ctl := c.read32(REG_EFUSE_CTRL)
	for a := range phys {
		ctl = ctl&^(BIT_MASK_EF_DATA|BITS_EF_ADDR) | uint32(a)&BIT_MASK_EF_ADDR<<BIT_SHIFT_EF_ADDR
		c.write32(REG_EFUSE_CTRL, ctl&^BIT_EF_FLAG)
		c.poll("efuse", REG_EFUSE_CTRL, 4, BIT_EF_FLAG, BIT_EF_FLAG)
		ctl = c.read32(REG_EFUSE_CTRL)
		phys[a] = byte(ctl)
		if c.err != nil {
			return c.err
		}
	}
	c.write8(REG_EFUSE_ACCESS, EFUSE_ACCESS_OFF)
	if c.err != nil {
		return c.err
	}
	m, err := decodeEfuse(phys)
	if err != nil {
		return err
	}
	copy(c.mac[:], m[efuseMAC:])
	copy(c.power[0][:], m[efusePower:])
	copy(c.power[1][:], m[efusePower+len(c.power[0]):])
	c.xtal = uint32(m[efuseXtal])
	c.rfe = uint32(m[efuseRFE])
	if c.rfe != 2 && c.rfe != 3 && c.rfe != 5 {
		return fmt.Errorf("unsupported RF front end type %d", c.rfe)
	}
	return nil
}
