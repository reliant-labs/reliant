"""PyTorch helpers (``pip install 'reliant-forge[torch]'``): bundle a model and
optimizer into one checkpoint state and restore it, unwrapping DDP/FSDP-style
``.module`` wrappers. A plain training loop needs nothing else::

    run = train.init()
    run.init_process_group(backend="gloo")
    start = train.torch.resume(run, model, optimizer)   # 0 when nothing is published
    for step in run.steps(start, total):
        ...
        if step % every == 0:
            run.checkpoints.save(step, train.torch.state(model, optimizer, step=step))
"""

from __future__ import annotations

from typing import Any, Dict, Optional

from ._run import Run


def _unwrap(model: Any) -> Any:
    return getattr(model, "module", model)


def state(model: Any, optimizer: Any = None, **extra: Any) -> Dict[str, Any]:
    """A checkpoint state: the model's (unwrapped) state dict, the
    optimizer's, and any ``extra`` entries."""
    out: Dict[str, Any] = {"model": _unwrap(model).state_dict()}
    if optimizer is not None:
        out["optimizer"] = optimizer.state_dict()
    out.update(extra)
    return out


def restore(st: Dict[str, Any], model: Any, optimizer: Any = None) -> None:
    _unwrap(model).load_state_dict(st["model"])
    if optimizer is not None and "optimizer" in st:
        optimizer.load_state_dict(st["optimizer"])


def resume(run: Run, model: Any, optimizer: Any = None, rank: Optional[int] = None) -> int:
    """Restore the newest published checkpoint into ``model`` and
    ``optimizer`` (span ``ml.checkpoint.load``); return the step to start
    from: the checkpoint's step + 1, or 0 when nothing is published."""
    store = run.checkpoints
    ckpt = store.latest_published()
    if ckpt is None:
        return 0
    restore(store.load(ckpt, rank=rank), model, optimizer)
    return ckpt.step + 1
