package workspace

// Export target formats (ExportProfile.TargetFormat).
const (
	FormatPDF       = "pdf"
	FormatEPUB      = "epub"
	FormatTexBundle = "tex-bundle"
)

// PreambleSourceKind says where an ExportProfile's preamble comes from.
type PreambleSourceKind string

// PreambleSourceKind values.
const (
	PreambleSourceSolver       PreambleSourceKind = "solver"
	PreambleSourceCustomFile   PreambleSourceKind = "custom_file"
	PreambleSourcePluginPreset PreambleSourceKind = "plugin_preset"
)

// ExportProfile is a persisted export configuration stored in
// project.luz.json exportProfiles[] (references/04 §ExportProfile). It lives
// in this package per D-02; internal/exporter uses type aliases.
//
// EngineID is ignored for FormatEPUB. AnnotationLayers maps a layer id to
// omit|footnote|endnote|margin.
type ExportProfile struct {
	ID                 string             `json:"id"`
	Name               string             `json:"name"`
	Slug               string             `json:"slug"`
	EnabledInBatch     bool               `json:"enabledInBatch"`
	CompositionID      string             `json:"compositionId"`
	TargetFormat       string             `json:"targetFormat"`
	OutputPattern      string             `json:"outputPattern"`
	EngineID           string             `json:"engineId"`
	PreambleSource     PreambleSourceKind `json:"preambleSource"`
	CustomPreamblePath string             `json:"customPreamblePath,omitempty"`
	SourcePresetID     string             `json:"sourcePresetId,omitempty"`
	PageGeometry       PageGeometry       `json:"pageGeometry"`
	PreambleValues     map[string]any     `json:"preambleValues,omitempty"`
	AnnotationLayers   map[string]string  `json:"annotationLayers,omitempty"`
	PluginData         PluginDataMap      `json:"pluginData,omitempty"`
}

// PageGeometry is the physical page setup of an ExportProfile, in millimetres.
type PageGeometry struct {
	TrimWidthMm    float64 `json:"trimWidthMm"`
	TrimHeightMm   float64 `json:"trimHeightMm"`
	BleedMm        float64 `json:"bleedMm"`
	MarginTopMm    float64 `json:"marginTopMm"`
	MarginBottomMm float64 `json:"marginBottomMm"`
	MarginInnerMm  float64 `json:"marginInnerMm"`
	MarginOuterMm  float64 `json:"marginOuterMm"`
	MirrorMargins  bool    `json:"mirrorMargins"`
}
