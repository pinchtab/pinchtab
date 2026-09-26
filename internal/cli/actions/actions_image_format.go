package actions

import (
	"fmt"
	"path/filepath"
	"strings"
)

const supportedImageFormats = "png, jpeg (.png, .jpg, .jpeg)"

var imageFormatByExtension = map[string]string{
	".png":  "png",
	".jpg":  "jpeg",
	".jpeg": "jpeg",
}

var unproducibleImageExtensions = map[string]bool{
	".webp": true, ".gif": true, ".bmp": true, ".tif": true, ".tiff": true, ".avif": true, ".heic": true,
}

func resolveImageFormat(formatFlag, outFile string) (string, error) {
	requested := strings.ToLower(strings.TrimSpace(formatFlag))
	if requested == "jpg" {
		requested = "jpeg"
	}
	ext := strings.ToLower(filepath.Ext(outFile))
	if unproducibleImageExtensions[ext] {
		return "", fmt.Errorf("-o %s: %s images cannot be produced; supported formats: %s", outFile, ext, supportedImageFormats)
	}
	inferred := imageFormatByExtension[ext]
	switch {
	case requested != "" && inferred != "" && requested != inferred:
		return "", fmt.Errorf("-o %s contradicts --format %s; supported formats: %s", outFile, formatFlag, supportedImageFormats)
	case requested != "":
		return requested, nil
	case inferred != "":
		return inferred, nil
	}
	return "jpeg", nil
}
