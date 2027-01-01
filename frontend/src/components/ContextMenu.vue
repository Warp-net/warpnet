<!-- SPDX-License-Identifier: AGPL-3.0-or-later -->
<template>
  <div
    v-if="sections.length"
    class="fixed inset-0 z-[10001]"
    data-testid="context-menu-backdrop"
    @click.stop="close"
    @mousedown.right="close"
    @contextmenu.prevent="close"
    @wheel.passive="close"
  >
    <div
      ref="menu"
      role="menu"
      class="absolute w-60 rounded-lg bg-lightest shadow-lg"
      :style="{ left: `${x}px`, top: `${y}px` }"
      @click.stop
      @mousedown.right.stop
      @contextmenu.prevent.stop
    >
      <div
        v-for="(section, i) in sections"
        :key="i"
        role="group"
        :class="i > 0 ? 'mt-1 pt-1 border-t border-[color:var(--gd-tab-edge)]' : ''"
      >
        <button
          v-for="item in section"
          :key="item.label"
          type="button"
          role="menuitem"
          :disabled="item.isDisabled"
          class="block w-full text-left px-3 py-2 text-sm outline-none flat-btn"
          :class="[
            item.isDestructive ? 'text-red-700 dark:text-red-500 font-semibold' : '',
            item.isDisabled ? 'opacity-40 cursor-default' : 'hover:bg-[color:var(--gd-tab-plate)] focus:bg-[color:var(--gd-tab-plate)]',
          ]"
          @click="choose(item)"
        >{{ item.label }}</button>
      </div>
    </div>
  </div>
</template>

<script>
import {copyText} from "@/lib/clipboard";
import {CanReadClipboard, ReadClipboard, SaveFile} from "@/lib/transport";
import {toast} from "@/lib/toast";
import {t} from "@/i18n";

const TEXT_FIELD = "textarea, input:not([type=checkbox]):not([type=radio]):not([type=file]):not([type=range]):not([type=color]):not([type=button]):not([type=submit])";
const EDGE_GAP = 8;
const EXTENSIONS = { jpeg: "jpg", quicktime: "mov", "x-m4v": "m4v", "svg+xml": "svg" };

const stopEvent = (event) => event.stopPropagation();

async function copy(text) {
  const isCopied = await copyText(text);
  if (!isCopied) toast.error(t("Couldn't copy"));
  return isCopied;
}

// execCommand, unlike assigning the value, keeps undo and fires the input
// event v-model listens to.
async function cut(field, text) {
  if (!(await copy(text))) return;
  field.focus();
  document.execCommand("delete");
}

async function paste(field) {
  let text;
  try {
    text = await ReadClipboard();
  } catch (err) {
    console.warn("clipboard read refused:", err);
    toast.error(t("Couldn't read the clipboard"));
    return;
  }
  if (!text) {
    toast.info(t("There is no text to paste"));
    return;
  }
  field.focus();
  document.execCommand("insertText", false, text);
}

function fieldItems(field) {
  const selected = field.type === "password" ? "" : field.value.slice(field.selectionStart, field.selectionEnd);
  const copyItem = { label: t("Copy"), isDisabled: !selected, run: () => copy(selected) };
  const selectAll = {
    label: t("Select all"),
    isDisabled: !field.value,
    run: () => { field.focus(); field.select(); },
  };
  if (field.readOnly) return [copyItem, selectAll];
  const items = [{ label: t("Cut"), isDisabled: !selected, run: () => cut(field, selected) }, copyItem];
  if (CanReadClipboard()) items.push({ label: t("Paste"), run: () => paste(field) });
  return [...items, selectAll];
}

function selectedTextAt(x, y) {
  const selection = window.getSelection();
  if (!selection?.rangeCount) return "";
  const isHit = Array.from(selection.getRangeAt(0).getClientRects())
    .some((r) => x >= r.left && x <= r.right && y >= r.top && y <= r.bottom);
  return isHit ? selection.toString() : "";
}

function linkItems(link) {
  // A click, so that the handlers routing links apply here as well.
  const items = [{ label: t("Open"), run: () => link.click() }];
  if (/^https?:\/\//i.test(link.getAttribute("href"))) {
    items.push({ label: t("Copy link"), run: () => copy(link.href) });
  }
  return items;
}

async function saveMedia(src) {
  try {
    const blob = await (await fetch(src)).blob();
    const subtype = blob.type.split("/")[1];
    const isSaved = await SaveFile(`warpnet-${Date.now()}.${EXTENSIONS[subtype] || subtype}`, blob);
    if (isSaved) toast.success(t("Saved"));
  } catch (err) {
    console.error("failed to save media:", err);
    toast.error(t("Couldn't save the file"));
  }
}

// Pictures and videos people post come as data: and blob: URLs, unlike the
// app's own artwork.
function mediaItems(media) {
  const src = media.currentSrc || media.src;
  if (!/^(data|blob):/.test(src)) return [];
  return [{ label: media.tagName === "VIDEO" ? t("Save video") : t("Save image"), run: () => saveMedia(src) }];
}

// A component adds its own items by setting event.menuItems while the
// contextmenu event bubbles up, and opts out by preventing its default.
function sectionsFor(event) {
  const field = event.target.closest(TEXT_FIELD);
  if (field) return field.disabled ? [] : [fieldItems(field)];
  const sections = [];
  const selected = selectedTextAt(event.clientX, event.clientY);
  if (selected) sections.push([{ label: t("Copy"), run: () => copy(selected) }]);
  const link = event.target.closest("a[href]");
  if (link) sections.push(linkItems(link));
  const media = event.target.closest("img, video");
  if (media) sections.push(mediaItems(media));
  if (event.menuItems?.length) sections.push(event.menuItems);
  return sections.filter((section) => section.length);
}

export default {
  name: "ContextMenu",
  data() {
    return { sections: [], x: 0, y: 0 };
  },
  methods: {
    async open(event) {
      // A long press on a touch screen is how text gets selected there.
      if (event.defaultPrevented || event.pointerType === "touch") return;
      const sections = sectionsFor(event);
      if (!sections.length) return;
      event.preventDefault();
      this._opener = document.activeElement;
      this.sections = sections;
      this.x = event.clientX;
      this.y = event.clientY;
      window.addEventListener("keydown", this.onKeydown, true);
      window.addEventListener("resize", this.close);
      window.addEventListener("blur", this.close);
      await this.$nextTick();
      const menu = this.$refs.menu;
      if (!menu) return;
      this.x = Math.max(EDGE_GAP, Math.min(this.x, window.innerWidth - menu.offsetWidth - EDGE_GAP));
      this.y = Math.max(EDGE_GAP, Math.min(this.y, window.innerHeight - menu.offsetHeight - EDGE_GAP));
    },
    close() {
      if (!this.sections.length) return;
      this.sections = [];
      this.stopListening();
      this._opener?.focus?.({ preventScroll: true });
      this._opener = null;
    },
    stopListening() {
      window.removeEventListener("keydown", this.onKeydown, true);
      window.removeEventListener("resize", this.close);
      window.removeEventListener("blur", this.close);
    },
    choose(item) {
      this.close();
      item.run();
    },
    // Keys belong to the menu while it is open, their keyup included: other
    // views close overlays on Escape and submit fields on Enter by it. Focus
    // stays put until an arrow is pressed: WebKit would drop the selection.
    onKeydown(event) {
      event.stopPropagation();
      if (!this.$refs.menu.contains(event.target)) event.preventDefault();
      window.addEventListener("keyup", stopEvent, { capture: true, once: true });
      if (event.key === "Escape" || event.key === "Tab") {
        event.preventDefault();
        this.close();
        return;
      }
      if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
      event.preventDefault();
      const items = Array.from(this.$refs.menu.querySelectorAll("button:not(:disabled)"));
      const at = items.indexOf(document.activeElement);
      const next = event.key === "ArrowDown" ? at + 1 : Math.max(at, 0) - 1;
      items.at(next % items.length)?.focus();
    },
  },
  mounted() {
    document.addEventListener("contextmenu", this.open);
  },
  beforeUnmount() {
    document.removeEventListener("contextmenu", this.open);
    this.stopListening();
  },
};
</script>
