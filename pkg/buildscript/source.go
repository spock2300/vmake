package buildscript

type SourceLink struct {
	Path        string
	Commit      string
	Native      bool
	LocalSource bool
}

type Source struct {
	Path      string
	Name      string
	Dir       string
	Remote    bool
	Container string
	RelPath   string
	Repo      string
	RepoURL   string
	URL       string
	Commit    string
	Link      *SourceLink
	Script    ScriptOptions
}

func NewSource(name, path, dir string, remote bool) *Source {
	return &Source{
		Name:   name,
		Path:   path,
		Dir:    dir,
		Remote: remote,
	}
}

func (s Source) IsLocal() bool  { return !s.Remote }
func (s Source) IsRemote() bool { return s.Remote }
