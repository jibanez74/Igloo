package scanner

import (
	"bytes"
	"os"
	"strconv"
	"strings"
)

// Mounts never touches a mounted filesystem, so a dead share cannot stall it.
func Mounts() ([]Mount, error) {
	table, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	return ParseMountInfo(table), nil
}

func ParseMountInfo(table []byte) []Mount {
	var mounts []Mount
	// Split, not scanned: an overlay mount line can outgrow a Scanner's token
	// limit, dropping every mount after it.
	for _, line := range bytes.Split(table, []byte("\n")) {
		fields := strings.Fields(string(line))
		if len(fields) < 5 {
			continue
		}
		for i := 5; i < len(fields)-1; i++ {
			if fields[i] == "-" {
				mounts = append(mounts, Mount{Point: unescapeMountPoint(fields[4]), Type: fields[i+1]})
				break
			}
		}
	}
	return mounts
}

func unescapeMountPoint(field string) string {
	escaped := strings.Contains(field, `\`)
	if !escaped {
		return field
	}
	var decoded strings.Builder
	for i := 0; i < len(field); i++ {
		if field[i] == '\\' && i+3 < len(field) {
			value, err := strconv.ParseUint(field[i+1:i+4], 8, 8)
			if err == nil {
				decoded.WriteByte(byte(value))
				i += 3
				continue
			}
		}
		decoded.WriteByte(field[i])
	}
	return decoded.String()
}
