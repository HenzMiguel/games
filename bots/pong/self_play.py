"""Expose both perspectives of one Pong match to a shared SB3 policy."""

import numpy as np
from stable_baselines3.common.vec_env import VecEnv

from .pong_env import ProtocolError


class PongSelfPlay(VecEnv):
    """Two observation slots and a single synchronized match."""

    def __init__(self, env):
        self._match = env
        self._actions = None
        self._left_observation = None
        self._left_info = None
        super().__init__(2, env.observation_space, env.action_space)

    @staticmethod
    def _left_view(observation, info):
        motion = info.get("left_motion")
        if type(motion) not in (int, float) or not -1 <= motion <= 1:
            raise ProtocolError("Self-play requires the left paddle's motion")
        bx, by, vx, vy, left_y, right_y, _ = observation
        mirrored = np.array([1 - bx, by, -vx, vy, right_y, left_y, motion], dtype=np.float32)
        left_info = {
            "left_score": info["right_score"],
            "right_score": info["left_score"],
            "winner": 3 - info["winner"] if info["winner"] else 0,
        }
        return mirrored, left_info

    def reset(self):
        self._actions = None
        right, info = self._match.reset(seed=self._seeds[0], options={"self_play": True})
        self._left_observation, self._left_info = self._left_view(right, info)
        self.reset_infos = [self._left_info, info]
        self._reset_seeds()
        self._reset_options()
        return np.stack((self._left_observation, right))

    def step_async(self, actions):
        self._actions = tuple(actions)

    def step_wait(self):
        if self._actions is None:
            raise RuntimeError("Call step_async() before step_wait()")
        actions, self._actions = self._actions, None
        right, right_reward, terminated, truncated, info = self._match.step_pair(*actions)
        left, left_info = self._left_view(right, info)
        left_reward = self._match.reward(self._left_observation, self._left_info, left, left_info)
        self._left_observation, self._left_info = left, left_info

        observations = np.stack((left, right))
        rewards = np.array([left_reward, right_reward], dtype=np.float32)
        done = terminated or truncated
        infos = [dict(side, **{"TimeLimit.truncated": truncated and not terminated})
                 for side in (left_info, info)]
        if done:
            for terminal_observation, side_info in zip(observations, infos):
                side_info["terminal_observation"] = terminal_observation
            observations = self.reset()
        return observations, rewards, np.array([done, done]), infos

    def close(self):
        self._match.close()

    def get_attr(self, attr_name, indices=None):
        return [getattr(self._match, attr_name) for _ in self._get_indices(indices)]

    def set_attr(self, attr_name, value, indices=None):
        if list(self._get_indices(indices)):
            setattr(self._match, attr_name, value)

    def env_method(self, method_name, *args, indices=None, **kwargs):
        selected = list(self._get_indices(indices))
        if not selected:
            return []
        result = getattr(self._match, method_name)(*args, **kwargs)
        return [result for _ in selected]

    def env_is_wrapped(self, wrapper_class, indices=None):
        return [isinstance(self._match, wrapper_class) for _ in self._get_indices(indices)]
