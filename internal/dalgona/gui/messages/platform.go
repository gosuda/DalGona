package messages

import (
	"strconv"
	"strings"
)

func PlatformDisabled(name, reason string) string {
	quoted := strconv.Quote(name)
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return strings.Replace("{name} is disabled; enable it in the application before acting on it", "{name}", quoted, 1)
	}
	return strings.NewReplacer("{name}", quoted, "{reason}", trimmed).Replace("{name} is disabled ({reason}); enable it in the application before acting on it")
}

func PlatformNoProperty(iface, property string) string {
	return strings.NewReplacer("{interface}", iface, "{property}", property).Replace("{interface} has no property {property}; follow the AT-SPI interface XML")
}

func PlatformMissingInterface(iface string) string {
	return strings.Replace("the object does not implement {interface}; ask GetInterfaces first", "{interface}", iface, 1)
}

func PlatformWinRTLoadClass(class string) string {
	return strings.Replace("load the Windows Runtime class {class}; update Windows", "{class}", class, 1)
}

func PlatformWinRTCreateObject(class string) string {
	return strings.Replace("create the Windows Runtime object {class}; update Windows", "{class}", class, 1)
}

func PlatformX11ErrorCode(code byte) string {
	return strings.Replace("code {code}", "{code}", strconv.FormatUint(uint64(code), 10), 1)
}

func PlatformX11Rejected(request byte, name string, value uint32) string {
	text := "0x" + strconv.FormatUint(uint64(value), 16)
	return strings.NewReplacer("{request}", strconv.FormatUint(uint64(request), 10), "{name}", name, "{value}", text).Replace("the X server rejected request {request} with error {name} for value {value}; try again, and report the error if it repeats")
}
