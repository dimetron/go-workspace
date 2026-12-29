package usbproxy

import (
	"fmt"
	"strings"

	"z.gfire.dev/gvx/pkg/sentry/fsimpl/sys"

	"go-workspace/internal/usbfs"
)

const (
	busNum  = 1
	devNum  = 2
	devName = "1-1"
	ifName  = devName + ":1.0"
	devRoot = "gvx-usb" // below /sys/devices
)

type deviceStrings struct{ manufacturer, product, serial string }

func file(name, format string, a ...any) sys.NodeSpec {
	return sys.NodeSpec{Name: name, Kind: sys.NodeFile, Mode: 0o444, Content: fmt.Sprintf(format, a...) + "\n"}
}

func dir(name string, kids ...sys.NodeSpec) sys.NodeSpec {
	return sys.NodeSpec{Name: name, Kind: sys.NodeDir, Mode: 0o755, Children: kids}
}

func link(name, target string) sys.NodeSpec {
	return sys.NodeSpec{Name: name, Kind: sys.NodeSymlink, Mode: 0o777, Target: target}
}

// topology renders the sysfs view of one single-interface high-speed device,
// with the attributes that lsusb, libusb and udev read. desc is a device
// descriptor followed by a configuration descriptor.
func topology(desc []byte, s deviceStrings) (sys.TopologyAddition, error) {
	if len(desc) < 18+9+9 {
		return sys.TopologyAddition{}, fmt.Errorf("usb descriptors too short: %d bytes", len(desc))
	}
	d, c, i := desc[:18], desc[18:27], desc[27:36]
	u16 := func(b []byte) int { return int(b[0]) | int(b[1])<<8 }
	vid, pid, rev := u16(d[8:]), u16(d[10:]), u16(d[12:])
	product := fmt.Sprintf("PRODUCT=%x/%x/%x", vid, pid, rev)
	typ := fmt.Sprintf("TYPE=%d/%d/%d", d[4], d[5], d[6])
	modalias := fmt.Sprintf("usb:v%04Xp%04Xd%04Xdc%02Xdsc%02Xdp%02Xic%02Xisc%02Xip%02Xin%02X",
		vid, pid, rev, d[4], d[5], d[6], i[5], i[6], i[7], i[2])
	devt := fmt.Sprintf("%d:%d", usbfs.Major, usbfs.Minor(busNum, devNum))

	intf := dir(ifName,
		file("bInterfaceNumber", "%02x", i[2]),
		file("bAlternateSetting", "%2d", i[3]),
		file("bNumEndpoints", "%02x", i[4]),
		file("bInterfaceClass", "%02x", i[5]),
		file("bInterfaceSubClass", "%02x", i[6]),
		file("bInterfaceProtocol", "%02x", i[7]),
		file("modalias", "%s", modalias),
		file("uevent", "%s", strings.Join([]string{"DEVTYPE=usb_interface", product, typ,
			fmt.Sprintf("INTERFACE=%d/%d/%d", i[5], i[6], i[7]), "MODALIAS=" + modalias}, "\n")),
		link("subsystem", "../../../../bus/usb"),
	)
	dev := dir(devName,
		file("busnum", "%d", busNum),
		file("devnum", "%d", devNum),
		file("devpath", "1"),
		file("dev", "%s", devt),
		file("speed", "480"),
		file("version", " %x.%02x", d[3], d[2]),
		file("maxchild", "0"),
		file("idVendor", "%04x", vid),
		file("idProduct", "%04x", pid),
		file("bcdDevice", "%04x", rev),
		file("bDeviceClass", "%02x", d[4]),
		file("bDeviceSubClass", "%02x", d[5]),
		file("bDeviceProtocol", "%02x", d[6]),
		file("bMaxPacketSize0", "%d", d[7]),
		file("bNumConfigurations", "%d", d[17]),
		file("bNumInterfaces", "%2d", c[4]),
		file("bConfigurationValue", "%d", c[5]),
		file("bmAttributes", "%02x", c[7]),
		file("bMaxPower", "%dmA", int(c[8])*2),
		file("manufacturer", "%s", s.manufacturer),
		file("product", "%s", s.product),
		file("serial", "%s", s.serial),
		sys.NodeSpec{Name: "descriptors", Kind: sys.NodeBinaryFile, Mode: 0o444, Binary: desc},
		file("uevent", "%s", strings.Join([]string{
			fmt.Sprintf("MAJOR=%d", usbfs.Major),
			fmt.Sprintf("MINOR=%d", usbfs.Minor(busNum, devNum)),
			"DEVNAME=" + usbfs.DevPath(busNum, devNum),
			"DEVTYPE=usb_device", product, typ,
			fmt.Sprintf("BUSNUM=%03d", busNum), fmt.Sprintf("DEVNUM=%03d", devNum)}, "\n")),
		link("subsystem", "../../../bus/usb"),
		intf,
	)
	at := "devices/" + devRoot + "/" + devName
	return sys.TopologyAddition{
		Devices: []sys.NodeSpec{dir(devRoot, dev)},
		Bus: []sys.NodeSpec{dir("usb", dir("devices",
			link(devName, "../../../"+at),
			link(ifName, "../../../"+at+"/"+ifName)))},
		DevChar: []sys.NodeSpec{link(devt, "../../"+at)},
	}, nil
}
