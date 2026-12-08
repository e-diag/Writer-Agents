import unittest
from types import SimpleNamespace as NS

from collector.logic import find_folder, first_url, folder_title, has_url_buttons, reactions_map


class MessageEntityUrl:  # mimics the Telethon class name check
    def __init__(self):
        self.url = None


class LogicTest(unittest.TestCase):
    def test_folder_title_variants(self):
        self.assertEqual(folder_title("News"), "News")
        self.assertEqual(folder_title(NS(text="News", entities=[])), "News")
        self.assertEqual(folder_title(None), "")

    def test_find_folder_case_insensitive(self):
        filters = [NS(title="Постинг"), NS(title=NS(text=" news ")), NS()]
        self.assertIs(find_folder(filters, "News"), filters[1])
        self.assertIsNone(find_folder(filters, "WrAgent"))

    def test_url_buttons(self):
        markup = NS(rows=[NS(buttons=[NS(text="x", url=None)]), NS(buttons=[NS(text="buy", url="https://a")])])
        self.assertTrue(has_url_buttons(markup))
        self.assertFalse(has_url_buttons(None))

    def test_reactions(self):
        r = NS(results=[NS(reaction=NS(emoticon="❤"), count=5), NS(reaction=NS(document_id=7), count=2)])
        self.assertEqual(reactions_map(r), {"❤": 5, "custom:7": 2})
        self.assertEqual(reactions_map(None), {})

    def test_first_url_skips_telegram(self):
        pairs = [(NS(url="https://t.me/other"), "x"), (MessageEntityUrl(), "https://github.com/x/y")]
        self.assertEqual(first_url(pairs), "https://github.com/x/y")
        self.assertEqual(first_url([]), "")


if __name__ == "__main__":
    unittest.main()
