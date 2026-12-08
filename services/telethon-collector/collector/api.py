"""HTTP client for the newsroom ingest API with retries and a small
in-memory buffer for signals that could not be delivered."""

from __future__ import annotations

import asyncio
import collections
import logging
from typing import Any

import aiohttp

log = logging.getLogger("collector.api")


class NewsroomAPI:
    def __init__(self, base_url: str, token: str) -> None:
        self.base_url = base_url
        self.token = token
        self.session: aiohttp.ClientSession | None = None
        self.pending: collections.deque[dict[str, Any]] = collections.deque(maxlen=1000)

    async def __aenter__(self) -> "NewsroomAPI":
        self.session = aiohttp.ClientSession(
            headers={"Authorization": f"Bearer {self.token}"},
            timeout=aiohttp.ClientTimeout(total=30),
        )
        return self

    async def __aexit__(self, *exc: object) -> None:
        if self.session:
            await self.session.close()

    async def request(self, method: str, path: str, payload: Any = None, retries: int = 3) -> Any:
        assert self.session is not None
        delay = 1.0
        for attempt in range(1, retries + 1):
            try:
                async with self.session.request(method, self.base_url + path, json=payload) as resp:
                    if resp.status < 300:
                        return await resp.json()
                    body = await resp.text()
                    if resp.status < 500 and resp.status != 429:
                        raise RuntimeError(f"{method} {path}: {resp.status} {body[:200]}")
                    log.warning("%s %s: %s (attempt %d)", method, path, resp.status, attempt)
            except (aiohttp.ClientError, asyncio.TimeoutError) as exc:
                log.warning("%s %s failed: %s (attempt %d)", method, path, exc, attempt)
            await asyncio.sleep(delay)
            delay *= 3
        raise RuntimeError(f"{method} {path}: newsroom unavailable")

    async def send_signal(self, payload: dict[str, Any]) -> None:
        try:
            await self.request("POST", "/internal/v1/signals", payload)
        except RuntimeError as exc:
            log.error("signal buffered: %s", exc)
            self.pending.append(payload)

    async def flush(self) -> None:
        while self.pending:
            payload = self.pending[0]
            try:
                await self.request("POST", "/internal/v1/signals", payload, retries=1)
            except RuntimeError:
                return
            self.pending.popleft()
