package media

import (
	"fmt"
	"strings"
)

type Quality string

const (
	Quality480p  Quality = "480p"
	Quality720p  Quality = "720p"
	Quality1080p Quality = "1080p"
)

func ParseQuality(value string) (Quality, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "480p", "sd", "low":
		return Quality480p, nil
	case "", "720p", "hd":
		return Quality720p, nil
	case "1080p", "fullhd", "fhd":
		return Quality1080p, nil
	default:
		return "", fmt.Errorf("chon chat luong: 480p, 720p (HD) hoac 1080p (Full HD)")
	}
}

func (q Quality) ID() byte {
	switch q {
	case Quality720p:
		return 2
	case Quality1080p:
		return 3
	default:
		return 1
	}
}

type videoSettings struct {
	width, height, fps                    int
	preset, bitrate, maxrate, buffer, crf string
}

func settings(q Quality) (videoSettings, error) {
	switch q {
	case "":
		return videoSettings{640, 480, 25, "ultrafast", "700k", "700k", "280k", ""}, nil // Legacy profile follows mquan low-latency tuning.
	case Quality480p:
		return videoSettings{640, 480, 25, "veryfast", "", "2000k", "600k", "22"}, nil
	case Quality720p:
		return videoSettings{1280, 720, 30, "veryfast", "", "4500k", "1200k", "20"}, nil
	case Quality1080p:
		return videoSettings{1920, 1080, 30, "veryfast", "", "8000k", "2400k", "19"}, nil
	default:
		return videoSettings{}, fmt.Errorf("unsupported video quality")
	}
}
