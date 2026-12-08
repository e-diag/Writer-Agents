#!/usr/bin/env python3
"""Telethon collector — reads Telegram channels via User Account."""

from __future__ import annotations

import asyncio
import hashlib
import json
import logging
import os
import sys
from datetime import datetime, timezone

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
log = logging.getLogger("telethon-collector")

try:
    import nats
    from telethon import TelegramClient, events
    from telethon.tl.types import Channel, Chat
except ImportError:
    log.error("Install dependencies: pip install telethon nats-py")
    sys.exit(1)


API_ID = int(os.getenv("TELETHON_API_ID", "0"))
API_HASH = os.getenv("TELETHON_API_HASH", "")
SESSION = os.getenv("TELETHON_SESSION_PATH", "/data/telethon.session")
NATS_URL = os.getenv("NATS_URL", "nats://localhost:4222")
SUBJECT_SIGNAL = "newsroom.ingest.signal.received.v1"
SUBJECT_DISCOVERED = "newsroom.admin.source.discovered.v1"


def content_hash(text: str) -> str:
    normalized = " ".join(text.split())
    return hashlib.sha256(normalized.encode("utf-8")).hexdigest()


async def publish(nc, subject: str, payload: dict) -> None:
    await nc.publish(subject, json.dumps(payload, default=str).encode("utf-8"))
    await nc.flush()


async def main() -> None:
    if not API_ID or not API_HASH:
        log.error("TELETHON_API_ID and TELETHON_API_HASH required")
        sys.exit(1)

    nc = await nats.connect(NATS_URL)
    client = TelegramClient(SESSION, API_ID, API_HASH)
    await client.start()
    log.info("Telethon session started")

    known_sources: set[int] = set()

    async def register_channel(entity) -> None:
        if not isinstance(entity, (Channel, Chat)):
            return
        cid = entity.id
        if cid in known_sources:
            return
        known_sources.add(cid)
        username = getattr(entity, "username", "") or ""
        title = getattr(entity, "title", "") or username
        payload = {
            "telegram_channel_id": cid,
            "username": username,
            "title": title,
        }
        await publish(nc, SUBJECT_DISCOVERED, payload)
        log.info("Discovered source: %s (@%s)", title, username)

    @client.on(events.ChatAction)
    async def on_chat_action(event):  # noqa: ANN001
        if event.user_added or event.user_joined:
            entity = await event.get_chat()
            await register_channel(entity)

    dialogs = await client.get_dialogs()
    for d in dialogs:
        if d.is_channel:
            await register_channel(d.entity)

    @client.on(events.NewMessage(incoming=True))
    async def on_message(event):  # noqa: ANN001
        if not event.is_channel:
            return
        chat = await event.get_chat()
        await register_channel(chat)
        text = event.message.message or ""
        title = text.split("\n", 1)[0][:200] if text else "Media post"
        ch_id = event.chat_id
        msg_id = event.message.id
        h = content_hash(text or str(msg_id))
        payload = {
            "idempotency_key": f"telegram:{ch_id}:{msg_id}",
            "source_type": "telegram",
            "external_channel_id": ch_id,
            "external_message_id": msg_id,
            "title": title,
            "text": text,
            "content_hash": h,
            "media": [],
            "received_at": datetime.now(timezone.utc).isoformat(),
            "metadata": {"username": getattr(chat, "username", "") or ""},
        }
        await publish(nc, SUBJECT_SIGNAL, payload)
        log.info("Published signal %s:%s", ch_id, msg_id)

    log.info("Listening for channel messages...")
    await client.run_until_disconnected()


if __name__ == "__main__":
    asyncio.run(main())
