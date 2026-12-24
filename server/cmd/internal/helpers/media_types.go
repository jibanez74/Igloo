package helpers

// Served as stored; an AIFF track also as WAV, for browsers without AIFF.
var AudioMimeTypes = map[string]string{
	"mp3":  "audio/mpeg",
	"flac": "audio/flac",
	"m4a":  "audio/mp4",
	"opus": "audio/ogg",
	"ogg":  "audio/ogg",
	"aiff": "audio/aiff",
	"aif":  "audio/aiff",
	"aifc": "audio/aiff",
	"wav":  "audio/wav",
}

// Not mime.TypeByExtension: it is host-dependent (/etc/mime.types maps .webm to
// audio/webm; minimal images have no table), which varied direct-play
// eligibility by machine.
var VideoMimeTypes = map[string]string{
	"mp4":  "video/mp4",
	"m4v":  "video/mp4",
	"mkv":  "video/x-matroska",
	"webm": "video/webm",
	"avi":  "video/x-msvideo",
	"mov":  "video/quicktime",
}

// The scanners accept by extension and the stream handlers answer with the
// MIME type, so the accepted extensions are exactly the MIME tables' keys.
var (
	ValidAudioExtensions = extensionSet(AudioMimeTypes)
	ValidVideoExtensions = extensionSet(VideoMimeTypes)
)

func extensionSet(mimeTypes map[string]string) map[string]bool {
	set := make(map[string]bool, len(mimeTypes))
	for ext := range mimeTypes {
		set[ext] = true
	}
	return set
}
