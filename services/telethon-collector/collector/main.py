#!/usr/bin/env python3
"""Telegram collector for the eDiag newsroom.

Runs under the owner's Telegram user account and:
  * keeps the source list equal to the channels in the folder "News"
    (SOURCE_FOLDER), re-reading the folder every FOLDER_SYNC_SECONDS;
  * forwards new posts (albums as one post) with their photos and videos to
    the newsroom ingest API;
  * reports post views/reactions and channel stats of the target channels;
  * sends a heartbeat so the newsroom can alert when collection stops.

Commands:
  python -m collector.main login   one-time interactive login (phone + code)
  python -m collector.main run     the collector (default)
"""

from __future__ import annotations

import asyncio
import datetime as dt
import logging
import os
import sys
from typing import Any

from telethon import TelegramClient, events, functions, utils
from telethon.sessions import StringSession
from telethon.tl.types import Channel

from .api import NewsroomAPI
from .config import Config
from .logic import find_folder, first_url, has_url_buttons, reactions_map

VERSION = "2.0.0"
logging.basicConfig(level=os.getenv("LOG_LEVEL", "INFO").upper(), format="%(asctime)s %(levelname)s %(name)s %(message)s")
log = logging.getLogger("collector")


def make_client(cfg: Config) -> TelegramClient:
    session: Any = StringSession(cfg.string_session) if cfg.string_session else cfg.session_path
    if not cfg.string_session:
        os.makedirs(os.path.dirname(cfg.session_path) or ".", exist_ok=True)
    return TelegramClient(session, cfg.api_id, cfg.api_hash, device_model="eDiag Newsroom", app_version=VERSION)


async def login(cfg: Config) -> None:
    """Interactive login. Run once: docker compose run --rm collector login"""
    client = make_client(cfg)
    await client.start()  # asks for phone, code and 2FA password in the terminal
    me = await client.get_me()
    print(f"Logged in as {utils.get_display_name(me)} (id {me.id}). Session saved to {cfg.session_path}.")
    if "--string" in sys.argv:
        print("TELETHON_STRING_SESSION=" + StringSession.save(client.session))
    await client.disconnect()


class Collector:
    def __init__(self, cfg: Config, client: TelegramClient, api: NewsroomAPI) -> None:
        self.cfg = cfg
        self.client = client
        self.api = api
        self.active: dict[int, dict[str, str]] = {}
        self.folder_found = False
        # True after the first folder sync attempt; until then heartbeats are not
        # sent, so a fresh start does not look like a missing folder.
        self.folder_checked = False
        self.last_message_at: dt.datetime | None = None
        self.last_error = ""
        self.own_chats: list[str] = []

    # --- folder sync -----------------------------------------------------
    async def sync_folder(self) -> None:
        res = await self.client(functions.messages.GetDialogFiltersRequest())
        filters = getattr(res, "filters", res)
        folder = find_folder(filters, self.cfg.folder)
        if folder is None:
            self.folder_found = False
            log.warning("folder %r not found", self.cfg.folder)
            return
        self.folder_found = True
        peers = list(getattr(folder, "pinned_peers", []) or []) + list(getattr(folder, "include_peers", []) or [])
        excluded = {utils.get_peer_id(p) for p in getattr(folder, "exclude_peers", []) or []}
        entities: dict[int, Channel] = {}
        if getattr(folder, "broadcasts", False):
            async for d in self.client.iter_dialogs():
                if isinstance(d.entity, Channel) and d.entity.broadcast:
                    entities[utils.get_peer_id(d.entity)] = d.entity
        for peer in peers:
            try:
                ent = await self.client.get_entity(peer)
            except Exception as exc:  # noqa: BLE001 - one bad peer must not stop the sync
                log.warning("cannot resolve folder peer %s: %s", peer, exc)
                continue
            if isinstance(ent, Channel):
                entities[utils.get_peer_id(ent)] = ent
        own = {c.lower().lstrip("@") for c in self.own_chats}
        active: dict[int, dict[str, str]] = {}
        for pid, ent in entities.items():
            username = (getattr(ent, "username", "") or "").lower()
            if pid in excluded or (username and username in own):
                continue
            active[pid] = {"kind": "telegram", "external_id": str(pid), "username": ent.username or "", "title": ent.title or ""}
        result = await self.api.request("PUT", "/internal/v1/sources/telegram", {"origin": f"folder:{self.cfg.folder}", "sources": list(active.values())})
        added = set(active) - set(self.active)
        self.active = active
        log.info("folder synced: %s", result)
        if added and self.cfg.backfill_minutes > 0:
            await self.backfill(added, minutes=self.cfg.backfill_minutes)

    # --- messages --------------------------------------------------------
    async def handle(self, chat_id: int, messages: list[Any]) -> None:
        src = self.active.get(chat_id)
        if src is None:
            return
        first = messages[0]
        text = next((m.message for m in messages if m.message), "")
        media = []
        for i, m in enumerate(messages):
            item = await self.download(m, chat_id, i)
            if item:
                media.append(item)
        forwarded = ""
        if first.fwd_from is not None:
            forwarded = getattr(first.fwd_from, "from_name", "") or str(getattr(first.fwd_from, "from_id", "") or "")
        url = ""
        try:
            url = first_url(first.get_entities_text())
        except Exception:  # noqa: BLE001
            url = ""
        payload = {
            "source": src,
            "message_id": str(first.id),
            "text": text,
            "url": url,
            "posted_at": first.date.astimezone(dt.timezone.utc).isoformat(),
            "media": media,
            "meta": {"has_url_buttons": has_url_buttons(first.reply_markup), "forwarded_from": forwarded},
        }
        await self.api.send_signal(payload)
        self.last_message_at = dt.datetime.now(dt.timezone.utc)

    async def download(self, m: Any, chat_id: int, index: int) -> dict[str, Any] | None:
        kind = None
        if m.photo:
            kind = "photo"
        elif m.gif:
            kind = "animation"
        elif m.video and not m.video_note:
            kind = "video"
        if kind is None:
            return None
        size = getattr(m.file, "size", 0) or 0
        if size > self.cfg.media_max_bytes:
            log.info("skip %s %s/%s: %d bytes", kind, chat_id, m.id, size)
            return None
        folder = os.path.join(self.cfg.media_dir, "tg", str(abs(chat_id)))
        os.makedirs(folder, exist_ok=True)
        ext = getattr(m.file, "ext", "") or (".jpg" if kind == "photo" else ".mp4")
        path = os.path.join(folder, f"{m.id}_{index}{ext}")
        try:
            if not os.path.exists(path):
                await self.client.download_media(m, file=path)
        except Exception as exc:  # noqa: BLE001
            log.warning("download failed %s/%s: %s", chat_id, m.id, exc)
            return None
        file_id = ""
        f = getattr(m, "file", None)
        if f is not None and getattr(f, "id", None):
            file_id = str(f.id)
        return {"kind": kind, "path": path, "size_bytes": os.path.getsize(path), "file_unique_id": file_id}

    async def backfill(self, chat_ids: set[int], minutes: int) -> None:
        since = dt.datetime.now(dt.timezone.utc) - dt.timedelta(minutes=minutes)
        for chat_id in chat_ids:
            groups: dict[Any, list[Any]] = {}
            try:
                async for m in self.client.iter_messages(chat_id, limit=40):
                    if m.date < since:
                        break
                    groups.setdefault(m.grouped_id or ("single", m.id), []).append(m)
            except Exception as exc:  # noqa: BLE001
                log.warning("backfill %s failed: %s", chat_id, exc)
                continue
            for msgs in groups.values():
                msgs.sort(key=lambda x: x.id)
                await self.handle(chat_id, msgs)

    # --- stats -----------------------------------------------------------
    async def collect_stats(self) -> None:
        refs = await self.api.request("GET", "/internal/v1/posts/recent?days=7")
        by_chat: dict[str, list[dict[str, Any]]] = {}
        for r in refs or []:
            by_chat.setdefault(r["chat"], []).append(r)
        stats = []
        for chat, posts in by_chat.items():
            ids = [p["message_ids"][0] for p in posts if p.get("message_ids")]
            if not ids:
                continue
            msgs = await self.client.get_messages(chat, ids=ids)
            by_id = {m.id: m for m in msgs if m is not None}
            for p in posts:
                m = by_id.get(p["message_ids"][0]) if p.get("message_ids") else None
                if m is None:
                    continue
                stats.append({"post_id": p["post_id"], "views": m.views or 0, "forwards": m.forwards or 0, "reactions": reactions_map(m.reactions)})
        if stats:
            await self.api.request("POST", "/internal/v1/post-stats", stats)
        channel_stats = []
        for chat in self.own_chats:
            if not chat:
                continue
            try:
                full = await self.client(functions.channels.GetFullChannelRequest(chat))
                raw: dict[str, Any] = {}
                try:
                    bs = await self.client(functions.stats.GetBroadcastStatsRequest(channel=chat))
                    for name in ("followers", "views_per_post", "shares_per_post", "reactions_per_post", "enabled_notifications"):
                        v = getattr(bs, name, None)
                        if v is not None:
                            raw[name] = {k: getattr(v, k, None) for k in ("current", "previous", "part", "total")}
                except Exception as exc:  # noqa: BLE001 - needs admin rights and enough subscribers
                    raw["broadcast_stats_error"] = type(exc).__name__
                channel_stats.append({"chat": "@" + chat.lstrip("@"), "subscribers": full.full_chat.participants_count or 0, "raw": raw})
            except Exception as exc:  # noqa: BLE001
                log.warning("channel stats %s: %s", chat, exc)
        if channel_stats:
            await self.api.request("POST", "/internal/v1/channel-stats", channel_stats)

    # --- loops -----------------------------------------------------------
    async def heartbeat(self, status: str = "ok") -> None:
        if status == "ok" and not self.folder_checked:
            return
        if status == "ok" and not self.folder_found:
            status = "folder_missing"
        if status == "ok" and self.last_error:
            status = "error"
        payload = {
            "collector": "telegram",
            "status": status,
            "folder_found": self.folder_found,
            "sources": len(self.active),
            "error": self.last_error,
            "version": VERSION,
        }
        if self.last_message_at:
            payload["last_message_at"] = self.last_message_at.isoformat()
        try:
            await self.api.request("POST", "/internal/v1/heartbeat", payload, retries=1)
        except RuntimeError as exc:
            log.warning("heartbeat failed: %s", exc)

    async def every(self, seconds: int, fn: Any, name: str) -> None:
        while True:
            try:
                await fn()
                if name == "folder":
                    self.last_error = ""
            except Exception as exc:  # noqa: BLE001 - loops must survive errors
                log.exception("%s loop failed", name)
                self.last_error = f"{name}: {exc}"[:300]
            if name == "folder" and not self.folder_checked:
                self.folder_checked = True
                await self.heartbeat()
            await asyncio.sleep(seconds)


async def run(cfg: Config) -> None:
    problems = cfg.validate()
    if problems:
        for p in problems:
            log.error(p)
        sys.exit(2)
    client = make_client(cfg)
    async with NewsroomAPI(cfg.newsroom_url, cfg.ingest_token) as api:
        await client.connect()
        col = Collector(cfg, client, api)
        if not await client.is_user_authorized():
            # Stay alive and report, so the newsroom raises an alert instead of
            # the container restarting in a loop.
            log.error("Telegram session is not authorized: run `docker compose run --rm collector login`")
            while True:
                await col.heartbeat("auth_required")
                await asyncio.sleep(cfg.heartbeat_seconds)

        channels = await api.request("GET", "/internal/v1/channels")
        col.own_chats = [c["chat"].lstrip("@") for c in channels or [] if c.get("chat", "").startswith("@")]

        @client.on(events.NewMessage())
        async def on_message(event: events.NewMessage.Event) -> None:
            if event.message.grouped_id or event.chat_id not in col.active:
                return
            await col.handle(event.chat_id, [event.message])

        @client.on(events.Album())
        async def on_album(event: events.Album.Event) -> None:
            if event.chat_id not in col.active:
                return
            await col.handle(event.chat_id, sorted(event.messages, key=lambda m: m.id))

        async def beat() -> None:
            await api.flush()
            await col.heartbeat()

        tasks = [
            asyncio.create_task(col.every(cfg.folder_sync_seconds, col.sync_folder, "folder")),
            asyncio.create_task(col.every(cfg.heartbeat_seconds, beat, "heartbeat")),
            asyncio.create_task(col.every(cfg.stats_seconds, col.collect_stats, "stats")),
        ]
        log.info("collector %s started, folder %r", VERSION, cfg.folder)
        try:
            await client.run_until_disconnected()
        finally:
            for t in tasks:
                t.cancel()


def main() -> None:
    cfg = Config()
    cmd = sys.argv[1] if len(sys.argv) > 1 else "run"
    if cmd == "login":
        asyncio.run(login(cfg))
    elif cmd == "run":
        asyncio.run(run(cfg))
    else:
        print(__doc__)
        sys.exit(2)


if __name__ == "__main__":
    main()
