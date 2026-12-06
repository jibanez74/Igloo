package itunes

import (
	"context"
	"encoding/binary"
	"io"

	"igloo/cmd/internal/isobmff"
)

// boxes keeps the zero-largesize tolerance this reader has always had.
var boxes = isobmff.Reader{ZeroLargeSizeToEnd: true}

type CatalogIDs struct {
	Track int64
	Album int64
}

func ReadCatalogIDs(ctx context.Context, r io.ReaderAt, size int64) (CatalogIDs, error) {
	moov, err := isobmff.ReadMoov(ctx, r, size)
	if err != nil {
		return CatalogIDs{}, err
	}
	udta, found, err := boxes.FindChild(moov, 0, len(moov), "udta")
	if err != nil || !found {
		return CatalogIDs{}, err
	}
	meta, found, err := boxes.FindChild(moov, udta.PayloadStart, udta.End, "meta")
	if err != nil || !found {
		return CatalogIDs{}, err
	}
	// iTunes writes meta as a full box, with a version and flags word ahead of
	// its children; QuickTime-style meta starts with its hdlr child instead.
	childrenStart := meta.PayloadStart
	quickTime := meta.End-childrenStart >= 8 && string(moov[childrenStart+4:childrenStart+8]) == "hdlr"
	if !quickTime {
		childrenStart += 4
	}
	if childrenStart > meta.End {
		return CatalogIDs{}, nil
	}
	ilst, found, err := boxes.FindChild(moov, childrenStart, meta.End, "ilst")
	if err != nil || !found {
		return CatalogIDs{}, err
	}
	items, err := boxes.ChildBoxes(moov, ilst.PayloadStart, ilst.End)
	if err != nil {
		return CatalogIDs{}, err
	}

	var ids CatalogIDs
	for _, item := range items {
		var target *int64
		switch item.Type {
		case "cnID":
			target = &ids.Track
		case "plID":
			target = &ids.Album
		default:
			continue
		}
		value, err := integerItem(moov, item)
		if err != nil {
			return CatalogIDs{}, err
		}
		*target = value
	}
	return ids, nil
}

// The data payload holds a type word and a locale word ahead of the value; an
// unexpected width, or a value not positive, reads as absent.
func integerItem(moov []byte, item isobmff.Box) (int64, error) {
	data, found, err := boxes.FindChild(moov, item.PayloadStart, item.End, "data")
	if err != nil || !found {
		return 0, err
	}
	value := moov[data.PayloadStart:data.End]
	if len(value) < 8 {
		return 0, nil
	}
	value = value[8:]
	var id int64
	switch len(value) {
	case 4:
		id = int64(binary.BigEndian.Uint32(value))
	case 8:
		id = int64(binary.BigEndian.Uint64(value))
	default:
		return 0, nil
	}
	return max(id, 0), nil
}
