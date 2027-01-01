/*
 * Warpdroid - a Warpnet Android client.
 * Copyright (C) 2026 Warpdroid contributors.
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
package site.warpnet.warpdroid.voices

import java.io.File
import java.io.IOException

private const val MAX_LISTS = 100
private const val MIN_FREE_BYTES = 200L * 1024 * 1024
private val AUDIO_KEY = Regex("[0-9a-f]{64}")
private val UNSAFE = Regex("[^A-Za-z0-9-]")

class VoiceStore(
    private val findLimit: () -> Long,
    private val now: () -> Long = System::currentTimeMillis,
    private val findRoot: () -> File,
) {
    private val root by lazy(findRoot)
    private val sounds by lazy { File(root, "sounds") }
    private val lists by lazy { File(root, "lists") }
    private var used: Long? = null

    @Synchronized
    fun usedBytes(): Long = used ?: sounds.walk().filter { it.isFile }.sumOf { it.length() }.also { used = it }

    @Synchronized
    fun has(audioKey: String, part: SoundPart): Boolean = partFile(audioKey, part)?.length() == part.size.toLong()

    @Synchronized
    fun read(audioKey: String, part: SoundPart): ByteArray? {
        val file = partFile(audioKey, part)?.takeIf { it.length() == part.size.toLong() } ?: return null
        file.parentFile?.setLastModified(now())
        return try {
            file.readBytes()
        } catch (_: IOException) {
            null
        }
    }

    @Synchronized
    fun write(audioKey: String, part: SoundPart, sound: ByteArray) {
        val file = partFile(audioKey, part) ?: return
        if (has(audioKey, part) || !makeRoom(sound.size, audioKey)) return
        val folder = File(sounds, audioKey)
        folder.mkdirs()
        if (sounds.usableSpace < MIN_FREE_BYTES) return
        val before = usedBytes()
        val replaced = file.length()
        val draft = File(folder, "${file.name}.part")
        try {
            draft.writeBytes(sound)
            if (!draft.renameTo(file)) throw IOException("cannot keep a part of $audioKey")
            used = before - replaced + sound.size
        } catch (_: IOException) {
            draft.delete()
            used = null
        }
        folder.setLastModified(now())
    }

    @Synchronized
    fun drop(audioKey: String) {
        if (!AUDIO_KEY.matches(audioKey)) return
        File(sounds, audioKey).deleteRecursively()
        used = null
    }

    @Synchronized
    fun shrink() {
        makeRoom(0, "")
    }

    @Synchronized
    fun clear() {
        root.deleteRecursively()
        used = null
    }

    @Synchronized
    fun readList(name: String): String? = try {
        listFile(name).takeIf { it.isFile }?.readText()
    } catch (_: IOException) {
        null
    }

    @Synchronized
    fun writeList(name: String, json: String) {
        lists.mkdirs()
        try {
            listFile(name).writeText(json)
        } catch (_: IOException) {
            listFile(name).delete()
        }
        lists.listFiles().orEmpty().sortedByDescending { it.lastModified() }.drop(MAX_LISTS).forEach { it.delete() }
    }

    private fun makeRoom(size: Int, audioKey: String): Boolean {
        val target = findLimit() - size
        if (usedBytes() <= target) return true
        for (folder in sounds.listFiles().orEmpty().filter { it.name != audioKey }.sortedBy { it.lastModified() }) {
            folder.deleteRecursively()
            used = null
            if (usedBytes() <= target) return true
        }
        return false
    }

    private fun partFile(audioKey: String, part: SoundPart): File? =
        if (AUDIO_KEY.matches(audioKey)) File(File(sounds, audioKey), part.offset.toString()) else null

    private fun listFile(name: String) = File(lists, "${name.replace(UNSAFE, "_")}.json")
}
