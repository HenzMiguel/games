package pong

import "encoding/json"

const maxSteps = 3600

type TrainingRequest struct {
	ID         uint64                     `json:"id"`
	Method     string                     `json:"method"`
	Seed       *uint64                    `json:"seed"`
	Options    map[string]json.RawMessage `json:"options"`
	EpisodeID  uint64                     `json:"episode_id"`
	StepID     uint64                     `json:"step_id"`
	Action     *Action                    `json:"action"`
	LeftAction *Action                    `json:"left_action"`
}

type TrainingResponse struct {
	ID     uint64 `json:"id"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

type TrainingSession struct {
	match   *Match
	episode uint64
	step    uint64
	done    bool
}

func (s *TrainingSession) observation() []float64 {
	m := s.match
	return []float64{
		m.Ball.X / Width,
		m.Ball.Y / Height,
		m.Ball.DX / 10,
		m.Ball.DY / 10,
		m.Left.Y / (Height - PaddleHeight),
		m.Right.Y / (Height - PaddleHeight),
		m.Right.Motion() / MaxMultiplier,
	}
}

func (s *TrainingSession) info() map[string]any {
	return map[string]any{
		"left_score":  s.match.Left.Score,
		"right_score": s.match.Right.Score,
		"winner":      s.match.Winner,
		"left_motion": s.match.Left.Motion() / MaxMultiplier,
	}
}

func NewTrainingSession(match *Match) *TrainingSession {
	return &TrainingSession{match: match}
}

func (s *TrainingSession) Done() bool { return s.done }

func (s *TrainingSession) Handle(req TrainingRequest, left Action) TrainingResponse {
	reply := TrainingResponse{ID: req.ID}
	switch req.Method {
	case "reset":
		if len(req.Options) != 0 {
			reply.Error = "Pong has no reset options"
			return reply
		}
		if req.Seed != nil {
			s.match.Seed(*req.Seed)
		}
		s.match.Reset()
		s.episode++
		s.step = 0
		s.done = false
		info := s.info()
		info["court"] = map[string]int{
			"width":         Width,
			"height":        Height,
			"paddle_height": PaddleHeight,
			"paddle_offset": PaddleOffset,
			"paddle_width":  PaddleWidth,
			"ball_radius":   BallRadius,
		}
		reply.Result = map[string]any{
			"episode_id": s.episode, "observation": s.observation(), "info": info,
		}
	case "step":
		if s.episode == 0 || s.done || req.EpisodeID != s.episode || req.StepID != s.step+1 {
			reply.Error = "step does not match an active episode and its next step"
			return reply
		}
		if req.Action == nil || *req.Action < Stay || *req.Action > Down {
			reply.Error = "Pong action must be 0 (stay), 1 (up), or 2 (down)"
			return reply
		}

		s.match.Step(left, *req.Action)
		s.step++
		terminated := s.match.Winner != 0
		truncated := s.step >= maxSteps && !terminated
		s.done = terminated || truncated
		reply.Result = map[string]any{
			"episode_id": s.episode, "step_id": s.step, "observation": s.observation(),
			"terminated": terminated, "truncated": truncated, "info": s.info(),
		}
	default:
		reply.Error = "unknown environment method"
	}
	return reply
}
