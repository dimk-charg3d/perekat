package vfs

// Entry is one file or folder in a listing.
type Entry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Dir      bool   `json:"dir"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	// Kind tells well-known folders apart: home, downloads, pictures and so on.
	Kind string `json:"kind,omitempty"`
}

// Result is the answer to an operation that describes files.
type Result struct {
	// Path is the folder that was listed, or the file or folder that was
	// made, and Parent the folder above a listed one, empty at the top.
	Path      string
	Parent    string
	Entries   []Entry
	Truncated bool
	Entry     *Entry
	// Count is how many files a folder holds; Free and Total describe the
	// disk it is on.
	Count int64
	Free  int64
	Total int64
}
