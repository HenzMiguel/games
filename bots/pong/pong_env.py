import json
from typing import NamedTuple

import gymnasium as gym
import numpy as np
from gymnasium import spaces

from ..webrtc_client import WebRTCClient, post_offer


class _Court(NamedTuple):
    width: int
    height: int
    paddle_height: int
    paddle_offset: int
    paddle_width: int
    ball_radius: int


class ProtocolError(RuntimeError):
    """The Pong peer rejected a request or returned an invalid reply."""


def _join_live(url, offer, timeout):
    answer = post_offer(url, offer, timeout, training="bot")
    if answer.get("role") != "guest":
        raise ConnectionError("Could not join the shared training match")
    return {"type": "answer", "sdp": answer["sdp"]}


class PongEnv(gym.Env):
    """Train as the right paddle against a scripted or human opponent."""

    def __init__(self, offer_url=None, *, live=False, **kwargs):
        self.action_space = spaces.Discrete(3)  # Stay, up, down.
        # Ball x/y and vx/vy, left and right paddle y, right paddle motion.
        self.observation_space = spaces.Box(
            low=np.array([0, 0, -1, -1, 0, 0, -1], dtype=np.float32),
            high=1.0,
            dtype=np.float32,
        )
        self._episode_id = None
        self._step_id = 0
        self._request_id = 0
        self._last_observation = None
        self._last_info = None
        self._court = None
        self._waiting_for_player = live
        if not live:
            self._client = WebRTCClient(
                offer_url or "http://127.0.0.1:8085/offer", channel_label="gymnasium-v1", **kwargs
            )
        else:
            self._client = WebRTCClient(
                offer_url or "http://127.0.0.1:8080/api/offer",
                channel_label="ctrl",
                signal=_join_live,
                **kwargs,
            )

    def reset(self, *, seed=None, options=None):
        super().reset(seed=seed)
        self._episode_id = None
        if self._waiting_for_player:
            self._client.exchange(
                '{"type":"training_wait"}',
                matches_reply=lambda raw: self._message(raw).get("type") == "training_ready",
            )
            self._waiting_for_player = False
        reply = self._request("reset", seed=seed, options=options or {})
        episode_id = reply.get("episode_id")
        if type(episode_id) is not int or episode_id <= 0:
            raise ProtocolError("Reset reply has no valid episode ID")
        obs, info = self._decode(reply)
        self._right_score_difference(info)
        self._court = self._decode_court(info)
        self._last_observation = obs.copy()
        self._last_info = info.copy()
        self._episode_id = episode_id
        self._step_id = 0
        return obs, info

    def step(self, action):
        return self._step(action)

    def step_pair(self, left_action, right_action):
        if not self.action_space.contains(left_action):
            raise ValueError("Pong left action must be 0 (stay), 1 (up), or 2 (down)")
        return self._step(right_action, left_action=int(left_action))

    def _step(self, action, **extra_actions):
        if self._episode_id is None:
            raise RuntimeError("Call reset() before stepping the environment")
        if not self.action_space.contains(action):
            raise ValueError("Pong action must be 0 (stay), 1 (up), or 2 (down)")
        episode_id = self._episode_id
        step_id = self._step_id + 1
        # A missing reply leaves the remote step outcome unknown. Require a reset.
        self._episode_id = None
        reply = self._request(
            "step", episode_id=episode_id, step_id=step_id, action=int(action), **extra_actions
        )
        if reply.get("episode_id") != episode_id or reply.get("step_id") != step_id:
            raise ProtocolError("Step reply does not match the requested transition")
        obs, info = self._decode(reply)
        terminated, truncated = reply.get("terminated"), reply.get("truncated")
        if type(terminated) is not bool or type(truncated) is not bool:
            raise ProtocolError("Step reply must contain boolean episode flags")
        reward = self.reward(self._last_observation, self._last_info, obs, info)
        self._last_observation = obs.copy()
        self._last_info = info.copy()
        self._step_id = step_id
        if not (terminated or truncated):
            self._episode_id = episode_id
        return obs, reward, terminated, truncated, info

    def reward(self, previous_observation, previous_info, observation, info):
        point_reward = self._right_score_difference(info) - self._right_score_difference(previous_info)
        previous_vx = float(previous_observation[2])
        ball_vx = float(observation[2])
        # Only a right-paddle return reverses a rightward ball between points.
        returned_ball = point_reward == 0 and previous_vx > 0 and ball_vx < 0
        approach_reward = 0.0
        if point_reward == 0 and previous_vx > 0 and ball_vx > 0:
            court = self._court
            if court is None:
                raise RuntimeError("Call reset() before computing the Pong reward")
            ball_x, ball_y, _, ball_vy = map(float, observation[:4])
            # Project to first contact with the right paddle, reflecting at the walls.
            contact_x = court.width - court.paddle_offset - court.paddle_width - court.ball_radius
            horizontal_distance = max(0.0, contact_x - court.width * ball_x)
            projected_y = court.height * ball_y + horizontal_distance * ball_vy / ball_vx
            wall_span = court.height - 2.0 * court.ball_radius
            phase = (projected_y - court.ball_radius) % (2.0 * wall_span)
            intercept = (court.ball_radius + min(phase, 2.0 * wall_span - phase)) / court.height
            previous_center = self._right_paddle_center(previous_observation, court)
            paddle_center = self._right_paddle_center(observation, court)
            approach_reward = abs(previous_center - intercept) - abs(paddle_center - intercept)
        return float(point_reward) + 0.25 * returned_ball + approach_reward

    @staticmethod
    def _right_paddle_center(observation, court):
        top = (court.height - court.paddle_height) * float(observation[5])
        return (top + court.paddle_height / 2.0) / court.height

    @staticmethod
    def _decode_court(info):
        geometry = info.get("court")
        if not isinstance(geometry, dict):
            raise ProtocolError("Reset reply must contain court geometry. Update the Pong peer.")
        dimensions = [geometry.get(field) for field in _Court._fields]
        if any(type(value) is not int or value < 0 for value in dimensions):
            raise ProtocolError("Pong court dimensions must be nonnegative integers")
        court = _Court(*dimensions)
        if (
            min(court.paddle_height, court.paddle_width, court.ball_radius) == 0
            or court.height <= max(court.paddle_height, 2 * court.ball_radius)
            or court.width <= court.paddle_offset + court.paddle_width + court.ball_radius
        ):
            raise ProtocolError("Pong court dimensions are inconsistent")
        return court

    @staticmethod
    def _right_score_difference(info):
        left, right = info.get("left_score"), info.get("right_score")
        if type(left) is not int or type(right) is not int or min(left, right) < 0:
            raise ProtocolError("Pong reply must contain both scores")
        return right - left

    def _request(self, method, **params):
        self._request_id += 1
        request_id = self._request_id
        message = json.dumps({"id": request_id, "method": method, **params}, allow_nan=False)
        response = None

        def matches_reply(raw):
            nonlocal response
            response = self._message(raw)
            return response.get("id") == request_id

        self._client.exchange(message, matches_reply=matches_reply)
        if "error" in response:
            raise ProtocolError(str(response["error"]))
        if not isinstance(response.get("result"), dict):
            raise ProtocolError("Expected a result object")
        return response["result"]

    @staticmethod
    def _message(raw):
        try:
            message = json.loads(raw)
        except ValueError as error:
            raise ProtocolError("Expected a JSON reply from Pong") from error
        if not isinstance(message, dict):
            raise ProtocolError("Expected a JSON object from Pong")
        if message.get("type") == "peer_left":
            raise ConnectionError("The Pong player left the match")
        return message

    def _decode(self, reply):
        if "observation" not in reply or not isinstance(reply.get("info"), dict):
            raise ProtocolError("Expected an observation and info object")
        try:
            obs = np.asarray(reply["observation"], dtype=np.float32)
        except (TypeError, ValueError, OverflowError) as error:
            raise ProtocolError("Pong observation must contain numbers") from error
        if not self.observation_space.contains(obs):
            raise ProtocolError("Pong observation has the wrong shape or is out of bounds")
        return obs, reply["info"]

    def close(self):
        self._client.close()
