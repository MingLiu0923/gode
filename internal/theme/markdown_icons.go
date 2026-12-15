package theme

import "github.com/egoist/mygo/plugins/sfsymbols"

var (
	IconOutline = IconSpec{
		SFName: "list.bullet", Weight: sfsymbols.Regular,
		Fallback: svg24(`<path d="M3 5h1m4 0h13M3 12h1m4 0h13M3 19h1m4 0h13"/>`),
	}
	IconFullWidth = IconSpec{
		SFName: "arrow.left.and.right", Weight: sfsymbols.Regular,
		Fallback: svg24(`<path d="M2 5v14M22 5v14M5 12h14M8 9l-3 3 3 3M16 9l3 3-3 3"/>`),
	}
	IconCenter = IconSpec{
		SFName: "text.aligncenter", Weight: sfsymbols.Regular,
		Fallback: svg24(`<path d="M3 5h18M7 10h10M3 15h18M7 20h10"/>`),
	}
	IconPreview = IconSpec{
		SFName: "eye", Weight: sfsymbols.Regular,
		Fallback: svg24(`<path d="M2 12q10-15 20 0-10 15-20 0Z"/><circle cx="12" cy="12" r="3"/>`),
	}
)
