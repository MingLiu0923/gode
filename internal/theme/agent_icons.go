package theme

import "github.com/egoist/mygo/plugins/sfsymbols"

var (
	IconQueuePrompt    = IconSpec{SFName: "text.badge.plus", Weight: sfsymbols.Medium, Fallback: svg24(`<path d="M3 5h18M3 11h12M3 17h7m7-4v8m-4-4h8"/>`)}
	IconCompactContext = IconSpec{SFName: "arrow.down.right.and.arrow.up.left", Weight: sfsymbols.Regular, Fallback: svg24(`<path d="M3 3l7 7m0-6v6H4m17 11l-7-7m6 0h-6v6"/>`)}
	IconSubagent       = IconSpec{SFName: "point.3.connected.trianglepath.dotted", Weight: sfsymbols.Regular, Fallback: svg24(`<circle cx="12" cy="5" r="3"/><circle cx="5" cy="19" r="3"/><circle cx="19" cy="19" r="3"/><path d="M12 8v4m-7 4v-4h14v4"/>`)}
)
