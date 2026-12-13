# Train against a WebRTC environment

## Play against the bot while it learns

From the repository root, run the relay.

```bash
(cd games && go run ./cmd/server)
```

In another terminal, with the bot dependencies installed, start the shared bot.

```bash
bots/.venv/bin/python -m bots.pong.bot --live
```

Open `http://127.0.0.1:8080` and press **B** to play. One player can use the shared
bot at a time. Use **↑/↓** to move the left paddle, **R** to start a rematch, and
**Esc** to leave and make the bot available to the next player.

The bot learns during play. It loads `bots/pong_dqn_100k.zip`, the checkpoint
trained on 100,000 self-play transitions, and saves updated weights
when a player leaves. Use `--output` to choose another checkpoint path. The bot
keeps running between players. If the trainer runs on another machine, pass the
relay's full `/api/offer` URL with `--offer-url`.

## Train with mirrored self-play

From the repository root, start the headless Pong peer.

```bash
go run ./games/cmd/pong-env
```

In another terminal, install the bot dependencies and start training.

```bash
python3 -m venv bots/.venv
bots/.venv/bin/python -m pip install -r bots/requirements.txt
bots/.venv/bin/python -m bots.pong.bot --timesteps 100000 --output pong_dqn
```

The DQN trainer saves `pong_dqn.zip`. Use `--timesteps 2048` for a short training run. The
default signaling URL is `http://127.0.0.1:8085/offer`. The peer listens on loopback by
default. To run the trainer and peer on different hosts with direct ICE connectivity, set
`-listen` on the Go peer and `--offer-url` on the trainer. The signaling endpoint has no
authentication, so expose it only to the trainer's network.

One DQN controls both paddles in offline self-play. The left paddle sees the ball
at `1 - x` with horizontal velocity `-vx`. Its own paddle occupies the right
paddle's observation slot. Ball Y, vertical velocity, and up/down actions retain
their directions. Serves alternate between sides in self-play. Each physics tick
provides two transitions, so 100,000 training steps advance 50,000 ticks.

Use `--scripted` to train the right paddle against the scripted opponent. In live
play, the human controls the left paddle and the DQN controls the right.
Actions `0`, `1`, and `2` mean stay, up, and down.
Python computes the reward from the change in score difference in `PongEnv`.
The bot gets +1 for scoring, −1 for conceding, and +0.25 for returning the ball.
While the ball approaches, moving the paddle closer to its projected path adds a
small reward and moving farther away subtracts one.
Episodes end at three points and are truncated at 3,600 ticks. The Go peer uses the same
match package as the browser game. Each WebRTC connection gets its own match.

## Tune DQN with Optuna

With the headless peer running, install Optuna and run the study.

```bash
bots/.venv/bin/python -m pip install 'optuna>=4,<5'
bots/.venv/bin/python -m bots.pong.tune --trials 10 --timesteps 100000 --workers 4 \
  --baseline bots/pong_dqn_100k.zip --output bots/pong_dqn_optuna_100k.zip
```

Every trial trains from scratch. The study tunes learning rate, discount factor,
and exploration duration. It ranks checkpoints by wins against the scripted
opponent, then point difference and successful returns. The JSON report lists
every trial and evaluates the winner on a separate set of seeds.

For a long study, pass `--study-dir bots/.studies/YOUR_STUDY` to keep the Optuna
database and all trial checkpoints. To resume an interrupted run, reuse that
directory with the same step budget and training seed. Completed trials count
toward `--trials`.

## Reuse the WebRTC client

`WebRTCClient` handles signaling and exchanges text or binary messages over the
data channel. A game adapter owns the message format and the Gymnasium API. In
`PongEnv`, Python defines `observation_space` and `action_space`, matches JSON
replies by request ID, and validates the game's replies.

The peer accepts an HTTP POST body with `type: "offer"` and `sdp` and returns
`type: "answer"` and `sdp`. Include the ICE candidates in the SDP. The Python client
opens a reliable, ordered data channel using the adapter's channel label. Pong uses
`gymnasium-v1` for the headless peer and `ctrl` for a live room. Both use the
following UTF-8 JSON requests.

| Method | Request fields in addition to `id` and `method` | Result fields |
| --- | --- | --- |
| `reset` | `seed` (integer or null), `options` (object) | `episode_id` (positive integer), `observation`, `info` (object) |
| `step` | `episode_id`, `step_id` (starts at 1), `action` | `episode_id`, `step_id`, `observation`, `terminated` and `truncated` (booleans), `info` (object) |

On reset, Pong includes `info.court` with `width`, `height`, `paddle_height`,
`paddle_offset`, `paddle_width`, and `ball_radius` in court pixels. The Python
bot uses these values to compute its reward. It requires a Go peer or browser
build that sends this metadata.

For headless self-play, set `options.self_play` to `true` on reset and include
`left_action` alongside the right paddle's `action` on every step. Replies include
left paddle movement in `info.left_motion` so Python can mirror that observation.

Echo the request ID in every reply. Send `{"id": 1, "result": {...}}` on success or
`{"id": 1, "error": "reason"}` when rejecting a request. Advance the simulation only for
the next step ID of the active episode. After a timeout, reset the environment to
resynchronize if the channel is still open.
