package dto

// VideoTaskUsage has a fixed schema. Unknown media facts are encoded as null.
type VideoTaskUsage struct {
	DynamicRange        string   `json:"dynamic_range,omitempty"`
	Duration            *float64 `json:"duration"`
	InputVideoDuration  *float64 `json:"input_video_duration"`
	OutputVideoDuration *float64 `json:"output_video_duration"`
	VideoCount          *int     `json:"video_count"`
	SR                  *int     `json:"SR"`
	FPS                 *int     `json:"fps"`
	Ratio               *string  `json:"ratio"`
}
