"""Pure helpers, kept free of Telethon imports so they are easy to test."""

from __future__ import annotations

from typing import Any, Iterable


def folder_title(raw: Any) -> str:
    """Dialog filter titles are plain strings in old layers and
    TextWithEntities objects in newer ones."""
    if raw is None:
        return ""
    if isinstance(raw, str):
        return raw
    text = getattr(raw, "text", None)
    return text if isinstance(text, str) else str(raw)


def find_folder(filters: Iterable[Any], name: str) -> Any | None:
    """Find a dialog filter (folder) by title, case-insensitive."""
    wanted = name.strip().casefold()
    for f in filters:
        if folder_title(getattr(f, "title", None)).strip().casefold() == wanted:
            return f
    return None


def has_url_buttons(reply_markup: Any) -> bool:
    rows = getattr(reply_markup, "rows", None) or []
    for row in rows:
        for button in getattr(row, "buttons", None) or []:
            if getattr(button, "url", None):
                return True
    return False


def reactions_map(reactions: Any) -> dict[str, int]:
    """Convert MessageReactions to {emoji: count}."""
    out: dict[str, int] = {}
    for rc in getattr(reactions, "results", None) or []:
        r = getattr(rc, "reaction", None)
        key = getattr(r, "emoticon", None) or (f"custom:{getattr(r, 'document_id', '')}" if r is not None else "?")
        out[key] = out.get(key, 0) + int(getattr(rc, "count", 0) or 0)
    return out


def first_url(pairs: Iterable[tuple[Any, str]] | None) -> str:
    """Return the first external (non t.me) link of a message.

    pairs come from Message.get_entities_text(), which already resolves the
    UTF-16 offsets Telegram uses for entities."""
    for entity, inner in pairs or []:
        url = getattr(entity, "url", None)
        if not url and type(entity).__name__ == "MessageEntityUrl":
            url = inner
        if url and "t.me/" not in url:
            return url
    return ""
