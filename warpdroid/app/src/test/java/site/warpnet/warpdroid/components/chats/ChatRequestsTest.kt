/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 *
 * This program is free software: you can redistribute it and/or modify it
 * under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or (at
 * your option) any later version.
 */
package site.warpnet.warpdroid.components.chats

import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import site.warpnet.transport.dto.Trust

class ChatRequestsTest {
    @Test
    fun `only untrusted strangers the owner has not accepted are requests`() = runBlocking {
        val asked = mutableListOf<List<String>>()
        val result = ChatRequests.unfamiliar(listOf("a", "b", "c", "", "a", "d"), { it == "c" }) { ids ->
            asked += ids
            mapOf("a" to Trust(isTrusted = false), "b" to Trust(isTrusted = true))
        }
        assertEquals(setOf("a"), result)
        assertEquals(listOf(listOf("a", "b", "d")), asked)
    }

    @Test
    fun `a failed trust lookup counts as familiar`() = runBlocking {
        val result = ChatRequests.unfamiliar(listOf("a"), { false }) { throw IllegalStateException("down") }
        assertTrue(result.isEmpty())
    }

    @Test
    fun `trust is asked in batches of a hundred`() = runBlocking {
        val ids = (0 until 250).map { "u$it" }
        val sizes = mutableListOf<Int>()
        val result = ChatRequests.unfamiliar(ids, { false }) { batch ->
            sizes += batch.size
            batch.associateWith { Trust(isTrusted = false) }
        }
        assertEquals(listOf(100, 100, 50), sizes)
        assertEquals(ids.toSet(), result)
    }
}
