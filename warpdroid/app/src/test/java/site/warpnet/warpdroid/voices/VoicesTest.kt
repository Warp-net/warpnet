/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import okio.ByteString.Companion.toByteString
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test
import site.warpnet.transport.WarpnetLimits.FIRST_SOUND_PART_BYTES
import site.warpnet.transport.WarpnetLimits.MAX_ATTACHED_VOICES
import site.warpnet.transport.WarpnetLimits.NEXT_SOUND_PART_BYTES
import site.warpnet.transport.dto.VoicesResponse
import site.warpnet.transport.dto.WarpnetVoice
import site.warpnet.warpdroid.components.voices.formatDuration
import site.warpnet.warpdroid.components.voices.nameFromFile

class VoicesTest {
    private fun voice(id: String, speaker: String = "", album: String = "", userId: String = "anna") =
        WarpnetVoice(id = id, userId = userId, speaker = speaker, title = "title $id", album = album, audioKey = id.repeat(64))

    private fun List<WarpnetVoice>.ids() = joinToString("") { it.id }

    @Test
    fun `attached voices belong to the author of the tweet`() {
        assertEquals(listOf("boris"), listOf(voice("a", userId = "somebody")).attachedBy("boris").map { it.userId })
    }

    @Test
    fun `broken and extra attached voices are dropped`() {
        val broken = listOf(voice("a").copy(title = ""), voice("b").copy(id = ""), voice("c").copy(audioKey = ""))
        assertTrue(broken.attachedBy("anna").isEmpty())
        assertEquals(MAX_ATTACHED_VOICES, List(20) { voice("a") }.attachedBy("anna").size)
        assertTrue(null.attachedBy("anna").isEmpty())
    }

    @Test
    fun `text made only of voice names is hidden`() {
        val voices = listOf(voice("a", "Anna"), voice("b"))
        assertEquals("Anna — title a\ntitle b", voices.names())
        assertEquals("", voices.names().withoutVoiceNames(voices))
        assertEquals("hello\ntitle b", "hello\ntitle b".withoutVoiceNames(voices))
        assertEquals("title a", "title a".withoutVoiceNames(null))
    }

    @Test
    fun `the parts cover the sound without gaps`() {
        val size = FIRST_SOUND_PART_BYTES + NEXT_SOUND_PART_BYTES * 2L + 5
        val parts = partsOf(size).toList()
        assertEquals(listOf(FIRST_SOUND_PART_BYTES, NEXT_SOUND_PART_BYTES, NEXT_SOUND_PART_BYTES, 5), parts.map { it.size })
        assertEquals(size, parts.last().offset + parts.last().size)
        for (part in parts) {
            assertEquals(part, partAt(part.offset, size))
            assertEquals(part, partAt(part.offset + part.size - 1, size))
        }
        assertEquals(listOf(SoundPart(0, 10)), partsOf(10).toList())
        assertTrue(partsOf(0).none())
    }

    @Test
    fun `sound is read from an answer with other fields`() {
        val sound = ByteArray(300) { it.toByte() }
        val base64 = sound.toByteString().base64()
        assertArrayEquals(sound, readData("""{"offset":3,"extra":{"a":[1]},"data":"$base64"}""".toByteArray()))
        assertNull(readData("""{"offset":3}""".toByteArray()))
    }

    @Test
    fun `the end cursor means there are no more pages`() {
        assertTrue(VoicesResponse(listOf(voice("a")), 60, "50").toPage().hasMore)
        assertFalse(VoicesResponse(listOf(voice("a")), 1, "end").toPage().hasMore)
        assertFalse(VoicesResponse().toPage().hasMore)
    }

    @Test
    fun `a page that overlaps the previous one adds only new voices`() {
        assertEquals("abc", listOf(voice("a"), voice("b")).plusNew(listOf(voice("b"), voice("c"))).ids())
    }

    @Test
    fun `voices are grouped by the author and the album`() {
        val voices = listOf(voice("a", "Anna", "Road"), voice("b", "anna", "road"), voice("c", "Anna"), voice("d", "Boris"))
        val speakers = voices.bySpeakers()
        assertEquals(listOf("Anna", "Boris"), speakers.map { it.name })
        assertEquals(listOf("ab", "c"), speakers.first().albums.map { it.voices.ids() })
        assertEquals("abc", speakers.first().voices.ids())
    }

    @Test
    fun `updates are grouped by the person and the time`() {
        val voices = listOf(
            voice("a").copy(createdAt = "1"),
            voice("b").copy(createdAt = "1"),
            voice("c").copy(createdAt = "2"),
            voice("d", userId = "boris").copy(createdAt = "2"),
        )
        assertEquals(listOf("ab", "c", "d"), voices.byUpdates().map { it.ids() })
    }

    @Test
    fun `a voice moves only inside its album`() {
        val voices = listOf(voice("a", "Anna"), voice("b", "Anna"), voice("c", "Boris"))
        assertEquals("bac", voices.shifted(voices[0], 1).ids())
        assertEquals("bac", voices.shifted(voices[1], -1).ids())
        assertSame(voices, voices.shifted(voices[1], 1))
        assertSame(voices, voices.shifted(voices[0], -1))
    }

    @Test
    fun `the author and the title come from the file name`() {
        assertEquals("Анна" to "Сказка - часть 1", nameFromFile("Анна - Сказка - часть 1.MP3"))
        assertEquals("Anna" to "Night tale", nameFromFile("Anna_–_Night__tale.mp3"))
        assertEquals("" to "note-1", nameFromFile("note-1.mp3"))
    }

    @Test
    fun `durations are readable`() {
        assertEquals("0:05", formatDuration(5_900))
        assertEquals("12:34", formatDuration(754_000))
        assertEquals("1:02:03", formatDuration(3_723_000))
    }
}
