package site.warpnet.warpdroid.components.compose

import org.junit.Assert.assertEquals
import org.junit.Test

class ComposeTokenizerTest {
    private val tokenizer = ComposeTokenizer()

    @Test
    fun mentionIsAToken() {
        val text = "hi @ali"
        assertEquals(3, tokenizer.findTokenStart(text, text.length))
    }

    @Test
    fun mentionAtTheStartIsAToken() {
        val text = "@ali"
        assertEquals(0, tokenizer.findTokenStart(text, text.length))
    }

    @Test
    fun hashtagAndEmojiAreNotTokens() {
        for (text in listOf("hi #tag", "hi :smile")) {
            assertEquals(text.length, tokenizer.findTokenStart(text, text.length))
        }
    }

    @Test
    fun atInsideAWordIsNotAMention() {
        val text = "mail@host"
        assertEquals(text.length, tokenizer.findTokenStart(text, text.length))
    }
}
