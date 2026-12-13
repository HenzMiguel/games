"""Tune the shared self-play DQN with full-length Optuna trials."""

import argparse
import json
import shutil
from concurrent.futures import ProcessPoolExecutor, as_completed
from contextlib import nullcontext
from multiprocessing import get_context
from pathlib import Path
from tempfile import TemporaryDirectory
from urllib.error import URLError

import optuna
import torch
from stable_baselines3 import DQN
from stable_baselines3.common.callbacks import BaseCallback

from .pong_env import PongEnv
from .self_play import PongSelfPlay

VALIDATION_SEEDS = tuple(range(210, 218))
TEST_SEEDS = tuple(range(100, 112))
BASELINE_PARAMETERS = {"learning_rate": 0.0001, "gamma": 0.99, "exploration_fraction": 0.4}
PEER_FAILURES = (ConnectionError, TimeoutError, URLError)
PEER_TIMEOUT = 60


def evaluate(model, offer_url, seeds):
    results = {"wins": 0, "losses": 0, "draws": 0, "points_for": 0, "points_against": 0, "returns": 0}
    with PongEnv(offer_url, connect_timeout=PEER_TIMEOUT, timeout=PEER_TIMEOUT) as env:
        for seed in seeds:
            obs, _ = env.reset(seed=seed)
            while True:
                incoming = obs[2] > 0
                action, _ = model.predict(obs, deterministic=True)
                obs, reward, terminated, truncated, info = env.step(action)
                results["returns"] += int(incoming and obs[2] < 0 and reward == 0.25)
                if terminated or truncated:
                    break
            outcome = ("draws", "losses", "wins")[info["winner"]]
            results[outcome] += 1
            results["points_for"] += info["right_score"]
            results["points_against"] += info["left_score"]
    return results


class _TrialProgress(BaseCallback):
    def __init__(self, trial_number, timesteps):
        super().__init__()
        self._trial_number = trial_number
        self._interval = max(4, timesteps // 5)
        self._next = self._interval

    def _on_step(self):
        if self.num_timesteps >= self._next:
            print(f"Trial {self._trial_number}: {self.num_timesteps:,} transitions", flush=True)
            self._next += self._interval
        return True


def _train_trial(offer_url, seed, timesteps, params, checkpoint, trial_number):
    torch.set_num_threads(1)
    for attempt in range(2):
        try:
            if checkpoint.is_file():
                model = DQN.load(checkpoint, device="cpu")
                if model.num_timesteps != timesteps:
                    raise RuntimeError(f"Expected {timesteps} transitions, got {model.num_timesteps}")
            else:
                with PongEnv(offer_url, connect_timeout=PEER_TIMEOUT, timeout=PEER_TIMEOUT) as env:
                    model = DQN(
                        "MlpPolicy", PongSelfPlay(env), device="cpu", seed=seed, train_freq=2, **params
                    )
                    model.learn(
                        total_timesteps=timesteps, log_interval=None,
                        callback=_TrialProgress(trial_number, timesteps),
                    )
                    if model.num_timesteps != timesteps:
                        raise RuntimeError(f"Expected {timesteps} transitions, got {model.num_timesteps}")
                    model.save(checkpoint)
            return evaluate(model, offer_url, VALIDATION_SEEDS)
        except PEER_FAILURES as error:
            if attempt:
                raise
            print(f"Trial {trial_number}: {error}. Reconnecting once.", flush=True)


def _suggest(trial):
    return {
        "learning_rate": trial.suggest_float("learning_rate", 3e-5, 1e-3, log=True),
        "gamma": trial.suggest_float("gamma", 0.97, 0.999),
        "exploration_fraction": trial.suggest_float("exploration_fraction", 0.15, 0.7),
    }


def _objective(results):
    # Wins take priority over point differential, then returns break ties.
    points = results["points_for"] - results["points_against"]
    return 100 * results["wins"] + points + 0.001 * results["returns"]


def _run_trials(study, args, directory):
    complete = optuna.trial.TrialState.COMPLETE
    completed = len(study.get_trials(deepcopy=False, states=(complete,)))
    connection_failures = 0
    with ProcessPoolExecutor(max_workers=args.workers, mp_context=get_context("spawn")) as pool:
        pending = {}

        def submit_trial():
            trial = study.ask()
            checkpoint = directory / f"trial_{trial.number}.zip"
            params = _suggest(trial)
            recovered_from = trial.user_attrs.get("recovered_from")
            if recovered_from is not None:
                shutil.copyfile(directory / f"trial_{recovered_from}.zip", checkpoint)
                print(f"Recovered checkpoint from trial {recovered_from}", flush=True)
            future = pool.submit(
                _train_trial, args.offer_url, args.seed, args.timesteps, params, checkpoint, trial.number,
            )
            pending[future] = trial
            print(f"Started trial {trial.number} with {params}", flush=True)

        for _ in range(min(args.workers, args.trials - completed)):
            submit_trial()
        while pending:
            future = next(as_completed(pending))
            trial = pending.pop(future)
            try:
                results = future.result()
            except PEER_FAILURES as error:
                study.tell(trial, state=optuna.trial.TrialState.FAIL)
                connection_failures += 1
                print(f"Trial {trial.number} ended after a connection error: {error}", flush=True)
                if connection_failures >= args.workers:
                    raise
            except Exception:
                study.tell(trial, state=optuna.trial.TrialState.FAIL)
                raise
            else:
                connection_failures = 0
                trial.set_user_attr("validation", results)
                value = _objective(results)
                study.tell(trial, value)
                completed += 1
                print(
                    f"Finished trial {trial.number} ({completed}/{args.trials}) "
                    f"with score {value:.3f} and {results}", flush=True,
                )
            if completed + len(pending) < args.trials:
                submit_trial()


def _open_study(args, directory):
    storage = None
    if args.study_dir is not None:
        storage = f"sqlite:///{(directory / 'study.sqlite3').as_posix()}"
    study = optuna.create_study(
        direction="maximize", study_name="pong-dqn", storage=storage, load_if_exists=True,
    )
    trial_count = len(study.trials)
    study.sampler = optuna.samplers.TPESampler(
        seed=args.seed + trial_count, n_startup_trials=8, constant_liar=True,
    )
    config = {"transitions_per_trial": args.timesteps, "training_seed": args.seed}
    if not study.trials:
        study.set_user_attr("config", config)
        study.enqueue_trial(BASELINE_PARAMETERS)
    elif study.user_attrs.get("config") != config:
        raise ValueError("Resume with the same --timesteps and --seed as the saved study")
    for trial in study.get_trials(deepcopy=False, states=(optuna.trial.TrialState.RUNNING,)):
        study.tell(trial.number, state=optuna.trial.TrialState.FAIL)
        if (directory / f"trial_{trial.number}.zip").is_file():
            study.enqueue_trial(trial.params, user_attrs={"recovered_from": trial.number})
    return study


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--offer-url", default="http://127.0.0.1:8085/offer")
    parser.add_argument("--timesteps", type=int, default=100_000, help="Self-play transitions per trial")
    parser.add_argument("--trials", type=int, default=10)
    parser.add_argument("--workers", type=int, default=1)
    parser.add_argument("--seed", type=int, default=42)
    parser.add_argument("--output", type=Path, default=Path("pong_dqn_optuna_100k.zip"))
    parser.add_argument("--baseline", type=Path, help="Existing checkpoint to evaluate on the test seeds")
    parser.add_argument("--study-dir", type=Path, help="Keep the study database and trial checkpoints for resuming")
    args = parser.parse_args()
    if args.trials < 1 or args.workers < 1 or args.timesteps < 4 or args.timesteps % 4:
        parser.error("trials and workers must be positive, and timesteps must be a positive multiple of 4")
    output = args.output.with_suffix(".zip")
    if args.baseline is not None and output.resolve() == args.baseline.resolve():
        parser.error("use a different output path from the baseline checkpoint")

    torch.set_num_threads(1)
    workspace = (
        TemporaryDirectory(prefix="pong-optuna-")
        if args.study_dir is None
        else nullcontext(args.study_dir)
    )
    with workspace as path:
        directory = Path(path).resolve()
        directory.mkdir(parents=True, exist_ok=True)
        study = _open_study(args, directory)
        _run_trials(study, args, directory)
        best = study.best_trial
        checkpoint = directory / f"trial_{best.number}.zip"
        test = evaluate(DQN.load(checkpoint, device="cpu"), args.offer_url, TEST_SEEDS)
        report = {
            "transitions_per_trial": args.timesteps,
            "training_seed": args.seed,
            "workers": args.workers,
            "validation_seeds": VALIDATION_SEEDS,
            "test_seeds": TEST_SEEDS,
            "objective": "100 * wins + points_for - points_against + 0.001 * returns",
            "best_trial": best.number,
            "test": test,
            "trials": [
                {
                    "number": trial.number,
                    "parameters": trial.params,
                    "score": trial.value,
                    "validation": trial.user_attrs["validation"],
                }
                for trial in study.get_trials(states=(optuna.trial.TrialState.COMPLETE,))
            ],
        }
        if args.baseline is not None:
            baseline = DQN.load(args.baseline, device="cpu")
            report["baseline_test"] = evaluate(baseline, args.offer_url, TEST_SEEDS)
        output.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(checkpoint, output)
        output.with_suffix(".json").write_text(json.dumps(report, indent=2) + "\n")
    print(f"Best trial {best.number}, test results {test}. Saved {output}.", flush=True)


if __name__ == "__main__":
    main()
