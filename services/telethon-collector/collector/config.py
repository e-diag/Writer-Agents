"""Collector configuration from environment variables."""

from __future__ import annotations

import os
from dataclasses import dataclass, field


def _int(name: str, default: int) -> int:
    try:
        return int(os.getenv(name, str(default)))
    except ValueError:
        return default


@dataclass
class Config:
    api_id: int = field(default_factory=lambda: _int("TELETHON_API_ID", 0))
    api_hash: str = field(default_factory=lambda: os.getenv("TELETHON_API_HASH", ""))
    session_path: str = field(default_factory=lambda: os.getenv("TELETHON_SESSION_PATH", "/data/session/collector"))
    string_session: str = field(default_factory=lambda: os.getenv("TELETHON_STRING_SESSION", ""))
    folder: str = field(default_factory=lambda: os.getenv("SOURCE_FOLDER", "News"))
    newsroom_url: str = field(default_factory=lambda: os.getenv("NEWSROOM_URL", "http://newsroom:8080").rstrip("/"))
    ingest_token: str = field(default_factory=lambda: os.getenv("INGEST_TOKEN", ""))
    media_dir: str = field(default_factory=lambda: os.getenv("MEDIA_DIR", "/data/media"))
    media_max_bytes: int = field(default_factory=lambda: _int("MEDIA_MAX_BYTES", 50 * 1024 * 1024))
    folder_sync_seconds: int = field(default_factory=lambda: _int("FOLDER_SYNC_SECONDS", 120))
    heartbeat_seconds: int = field(default_factory=lambda: _int("HEARTBEAT_SECONDS", 60))
    stats_seconds: int = field(default_factory=lambda: _int("STATS_SECONDS", 1800))
    backfill_minutes: int = field(default_factory=lambda: _int("BACKFILL_MINUTES", 60))

    def validate(self) -> list[str]:
        errors = []
        if not self.api_id or not self.api_hash:
            errors.append("TELETHON_API_ID and TELETHON_API_HASH are required (my.telegram.org)")
        if not self.ingest_token:
            errors.append("INGEST_TOKEN is required")
        return errors
