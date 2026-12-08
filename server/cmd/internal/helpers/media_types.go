package helpers

var ValidAudioExtensions = map[string]bool{
	"mp3":  true,
	"flac": true,
	"m4a":  true,
	"opus": true,
	"ogg":  true,
	"aiff": true,
	"aif":  true,
	"wav":  true,
}

// Served as stored: an AIFF track plays only where the browser decodes AIFF.
var AudioMimeTypes = map[string]string{
	"mp3":  "audio/mpeg",
	"flac": "audio/flac",
	"m4a":  "audio/mp4",
	"opus": "audio/ogg",
	"ogg":  "audio/ogg",
	"aiff": "audio/aiff",
	"aif":  "audio/aiff",
	"wav":  "audio/wav",
}

var ValidVideoExtensions = map[string]bool{
	"mp4":  true,
	"avi":  true,
	"mkv":  true,
	"mov":  true,
	"m4v":  true,
	"webm": true,
}

// Not mime.TypeByExtension: it is host-dependent (/etc/mime.types maps .webm to
// audio/webm; minimal images have no table), which varied direct-play
// eligibility by machine. Keys must match ValidVideoExtensions.
var VideoMimeTypes = map[string]string{
	"mp4":  "video/mp4",
	"m4v":  "video/mp4",
	"mkv":  "video/x-matroska",
	"webm": "video/webm",
	"avi":  "video/x-msvideo",
	"mov":  "video/quicktime",
}
