package types

type CmdKwargs struct {
	Offline             bool
	Refresh             bool
	Locked              bool
	Prefetch            bool
	Lockfile            string
	Server              string
	ApiPrefix           string
	AuthUrl             string
	Token               string
	DestDir             string
	CacheDir            string
	CollectionsOnly     bool
	RolesOnly           bool
	ArtifactsOnly       bool
	Namespace           string
	Name                string
	Version             string
	LatestOnly          bool
	RequirementsFile    string
	DownloadConcurrency int
	Verbose             bool
}
