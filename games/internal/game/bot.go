package game

import (
	"encoding/json"

	"github.com/henzmiguel/games/games/internal/pong"
)

type botMatch struct {
	session *pong.TrainingSession
	reset   *pong.TrainingRequest
}

func (r *room) updateBot(g *Game) {
	stepped := false
	for _, raw := range r.net.recv() {
		switch typeOf(raw) {
		case msgPeerLeft:
			r.leave(g, "Training bot disconnected")
			return
		case msgPeerJoined:
			continue
		}

		var req pong.TrainingRequest
		if json.Unmarshal([]byte(raw), &req) != nil || req.ID == 0 {
			continue
		}
		switch req.Method {
		case "reset":
			switch {
			case r.bot.reset != nil || r.mode == modePlaying:
				r.net.send(marshalMsg(pong.TrainingResponse{ID: req.ID, Error: "a match is already active or waiting for rematch"}))
			case r.mode == modeGameOver:
				r.bot.reset = &req
			case r.mode == modeHostWait:
				r.startBotRound(req)
			}
		case "step":
			if r.mode != modePlaying || stepped {
				r.net.send(marshalMsg(pong.TrainingResponse{ID: req.ID, Error: "no training tick is available"}))
				continue
			}
			stepped = true
			reply := r.bot.session.Handle(req, g.p1.action())
			r.net.send(marshalMsg(reply))
			if reply.Error == "" && r.bot.session.Done() {
				r.winner = g.match.Winner
				r.mode = modeGameOver
			}
		default:
			r.net.send(marshalMsg(pong.TrainingResponse{ID: req.ID, Error: "unknown environment method"}))
		}
	}
}

func (r *room) startBotRound(req pong.TrainingRequest) {
	reply := r.bot.session.Handle(req, pong.Stay)
	r.net.send(marshalMsg(reply))
	if reply.Error == "" {
		r.winner = 0
		r.mode = modePlaying
	}
}

func (r *room) rematchBot() {
	req := r.bot.reset
	r.bot.reset = nil
	r.mode = modeHostWait
	if req != nil {
		r.startBotRound(*req)
	}
}
