// Package domain holds asset-service's business rules: which uploaded files are refused because a
// browser could run them. It depends on the standard library only.
package domain

import (
	"path/filepath"
	"strings"
)

// activeTypes are file types a browser can run as a page, script, style or plug-in. They are never
// stored, whatever the platform settings allow; delivery also never shows them.
var activeTypes = map[string]bool{
	"text/html": true, "application/xhtml+xml": true, "text/xml": true, "application/xml": true,
	"text/javascript": true, "application/javascript": true, "application/ecmascript": true,
	"text/ecmascript": true, "application/x-javascript": true, "application/x-ecmascript": true,
	"text/jscript": true, "text/livescript": true, "text/xsl": true, "text/vbscript": true,
	"text/css": true, "text/cache-manifest": true, "multipart/related": true, "message/rfc822": true,
	"application/x-mimearchive": true, "application/x-shockwave-flash": true, "application/wasm": true,
}

// activeExtensions are file name endings a browser or the system opens as something that runs.
var activeExtensions = map[string]bool{
	".html": true, ".htm": true, ".xhtml": true, ".xht": true, ".shtml": true, ".shtm": true,
	".xml": true, ".xsl": true, ".xslt": true, ".rdf": true, ".xbl": true, ".svgz": true,
	".js": true, ".mjs": true, ".jse": true, ".css": true, ".mht": true, ".mhtml": true,
	".swf": true, ".hta": true, ".htc": true, ".vbs": true, ".wsf": true, ".wasm": true,
	".url": true, ".lnk": true,
}

// isActiveType reports whether any value of a declared or sniffed content type is active.
func isActiveType(contentType string) bool {
	for value := range strings.SplitSeq(contentType, ",") {
		mediaType, _, _ := strings.Cut(value, ";")
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		if activeTypes[mediaType] || strings.HasPrefix(mediaType, "text/javascript") ||
			(strings.HasSuffix(mediaType, "+xml") && mediaType != "image/svg+xml") {
			return true
		}
	}
	return false
}

// uploadExtension is a file name's extension as it would be stored: lower case, with every
// character the stored name drops removed and trailing dots cut, as Windows cuts them on saving.
func uploadExtension(filename string) string {
	name := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			return r
		}
		return -1
	}, strings.ToLower(filepath.Base(filename)))
	return filepath.Ext(strings.TrimRight(name, "."))
}

// IsActiveUpload reports whether a file must be refused because a browser could run it, by its type
// or its name. An SVG that starts with an XML prolog is sniffed as text/xml and is accepted: delivery
// sends an SVG only as a download.
func IsActiveUpload(contentType string, filename string) bool {
	extension := uploadExtension(filename)
	mediaType, _, _ := strings.Cut(contentType, ";")
	svgWithProlog := extension == ".svg" && strings.EqualFold(strings.TrimSpace(mediaType), "text/xml")
	return activeExtensions[extension] || (isActiveType(contentType) && !svgWithProlog)
}
