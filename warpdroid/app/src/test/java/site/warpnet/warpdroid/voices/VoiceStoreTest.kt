/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import java.io.File
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class VoiceStoreTest {
    @get:Rule
    val folder = TemporaryFolder()

    private var limit = 1000L
    private var time = 1_000_000L

    private fun key(letter: Char) = letter.toString().repeat(64)

    private fun store() = VoiceStore({ limit }, { time.also { time += 10_000 } }) { File(folder.root, "voices") }

    private fun part(index: Int, size: Int) = SoundPart(index * 1000L, size)

    private fun bytes(size: Int, value: Byte = 1) = ByteArray(size) { value }

    @Test
    fun `a written piece is read back only with the expected size`() {
        val store = store()
        store.write(key('a'), part(0, 100), bytes(100, 7))
        assertArrayEquals(bytes(100, 7), store.read(key('a'), part(0, 100)))
        assertNull(store.read(key('a'), part(0, 99)))
        assertNull(store.read(key('a'), part(1, 100)))
    }

    @Test
    fun `the limit is never exceeded and the least recently played goes first`() {
        val store = store()
        for (letter in "abc") store.write(key(letter), part(0, 300), bytes(300))
        store.read(key('a'), part(0, 300))
        store.write(key('d'), part(0, 300), bytes(300))
        assertTrue(store.usedBytes() <= limit)
        assertNull(store.read(key('b'), part(0, 300)))
        for (letter in "acd") assertNotNull(store.read(key(letter), part(0, 300)))
    }

    @Test
    fun `a file larger than the limit does not throw itself out`() {
        val store = store()
        repeat(5) { store.write(key('a'), part(it, 300), bytes(300)) }
        assertEquals(900, store.usedBytes())
        assertNotNull(store.read(key('a'), part(0, 300)))
        assertNull(store.read(key('a'), part(4, 300)))
    }

    @Test
    fun `a smaller limit shrinks the store at once`() {
        val store = store()
        for (letter in "abc") store.write(key(letter), part(0, 300), bytes(300))
        limit = 300
        store.shrink()
        assertEquals(300, store.usedBytes())
        assertNotNull(store.read(key('c'), part(0, 300)))
    }

    @Test
    fun `the used size survives a restart`() {
        store().write(key('a'), part(0, 300), bytes(300))
        assertEquals(300, store().usedBytes())
    }

    @Test
    fun `a wrong key never becomes a path`() {
        val store = store()
        store.write("../../evil", part(0, 10), bytes(10))
        assertNull(store.read("../../evil", part(0, 10)))
        assertFalse(File(folder.root.parentFile, "evil").exists())
        store.writeList("../list", "{}")
        assertEquals("{}", store.readList("../list"))
        assertEquals(listOf("voices"), folder.root.list()?.toList())
    }

    @Test
    fun `a dropped sound does not touch the others`() {
        val store = store()
        for (letter in "ab") store.write(key(letter), part(0, 300), bytes(300))
        store.drop(key('a'))
        assertFalse(store.has(key('a'), part(0, 300)))
        assertTrue(store.has(key('b'), part(0, 300)))
        assertEquals(300, store.usedBytes())
    }

    @Test
    fun `clearing removes sounds and lists`() {
        val store = store()
        store.write(key('a'), part(0, 300), bytes(300))
        store.writeList("voices", "{}")
        store.clear()
        assertEquals(0, store.usedBytes())
        assertNull(store.readList("voices"))
        store.write(key('a'), part(0, 300), bytes(300))
        assertEquals(300, store.usedBytes())
    }
}
