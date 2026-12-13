import argparse
import time
from pathlib import Path
from urllib.error import HTTPError, URLError

import torch
from stable_baselines3 import DQN
from stable_baselines3.common.env_checker import check_env

from .pong_env import PongEnv, ProtocolError
from .self_play import PongSelfPlay


LIVE_TRAINING_CHUNK = 50_000
LIVE_CHECKPOINT = Path(__file__).resolve().parents[1] / "pong_dqn_100k.zip"


def _new_model(env, seed, train_freq=4):
    return DQN(
        "MlpPolicy", env, device="cpu", seed=seed, exploration_fraction=0.4,
        train_freq=train_freq, verbose=1,
    )


def _train_offline(args, output):
    with PongEnv(args.offer_url) as env:
        if args.scripted:
            check_env(env)
            model = _new_model(env, args.seed)
        else:
            # Each self-play tick contributes two transitions.
            model = _new_model(PongSelfPlay(env), args.seed, train_freq=2)
        model.learn(total_timesteps=args.timesteps or 500_000)
        model.save(output)
        print(f"Saved {output}", flush=True)


def _serve(args, output):
    model = None
    target = None
    saved_steps = 0

    def save_progress():
        nonlocal saved_steps
        if model is not None and model.num_timesteps > saved_steps:
            model.save(output)
            saved_steps = model.num_timesteps
            print(f"Saved {output}", flush=True)

    try:
        while target is None or saved_steps < target:
            try:
                with PongEnv(args.offer_url, live=True, timeout=None) as env:
                    if model is None:
                        if output.is_file():
                            # Load against this env so SB3 adjusts from two training
                            # perspectives to one live player slot.
                            model = DQN.load(
                                output, env=env, device="cpu", exploration_initial_eps=0.1,
                                train_freq=4,
                            )
                            print(f"Continuing training from {output}", flush=True)
                        else:
                            model = _new_model(env, args.seed)
                        saved_steps = model.num_timesteps
                        if args.timesteps is not None:
                            target = saved_steps + args.timesteps
                    else:
                        model.set_env(env)
                    print("Shared bot is waiting for a player", flush=True)
                    while target is None or model.num_timesteps < target:
                        steps = LIVE_TRAINING_CHUNK
                        if target is not None:
                            steps = min(steps, target - model.num_timesteps)
                        model.learn(total_timesteps=steps, reset_num_timesteps=False, log_interval=1)
                        save_progress()
            except (ConnectionError, TimeoutError, URLError, ProtocolError) as error:
                if isinstance(error, HTTPError) and error.code == 409:
                    raise SystemExit("A training bot is already connected") from None
                print(error, flush=True)
                save_progress()
                if target is None or saved_steps < target:
                    time.sleep(1)
    except KeyboardInterrupt:
        print("Training stopped", flush=True)
    finally:
        save_progress()


def main():
    parser = argparse.ArgumentParser(description="Train DQN via self-play or against a human on the Pong relay")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--live", action="store_true", help="Serve the shared bot on the Pong relay")
    mode.add_argument("--scripted", action="store_true", help="Train against the scripted offline opponent")
    parser.add_argument("--offer-url", help="Override the headless or relay signaling URL")
    parser.add_argument("--timesteps", type=int, help="Training step limit")
    parser.add_argument("--seed", type=int, default=42)
    parser.add_argument("--output", type=Path, help="Model checkpoint path")
    args = parser.parse_args()
    if args.timesteps is not None and args.timesteps <= 0:
        parser.error("--timesteps must be positive")

    torch.set_num_threads(1)
    output = args.output or (LIVE_CHECKPOINT if args.live else Path("pong_dqn.zip"))
    if not output.suffix:
        output = output.with_suffix(".zip")

    if args.live:
        _serve(args, output)
    else:
        _train_offline(args, output)


if __name__ == "__main__":
    main()
