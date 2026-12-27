import { useCallback, useState, useSyncExternalStore } from 'react';
import { contentUrl } from '@/lib/files';

export const IMAGE_TYPES = [
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
] as const;
export type ImageType = (typeof IMAGE_TYPES)[number];
export const MAX_IMAGES = 4;
export const MAX_IMAGE_BYTES = 5 * 1024 * 1024;
export const MAX_FILES = 10;
export const MAX_FILE_BYTES = 20 * 1024 * 1024;
/** Pastes at or above 32 KiB automatically turn into a virtual text file chip. */
export const LARGE_PASTE_BYTES = 32 * 1024;
/**
 * Where large pastes are written in the agent's home as soon as they happen.
 * Under .agenthold, like screenshots, so it stays out of the project's git
 * status and the user's own files.
 */
export const DRAFT_DIR = '.agenthold/drafts';
export const LARGE_PASTE_NAME = 'pasted-text.txt';
/** Largest text the preview dialog renders; the file itself is never cut. */
export const MAX_PREVIEW_CHARS = 500_000;

/** An image waiting to be sent with a message. */
export interface Attachment {
  id: string;
  name: string;
  mimeType: ImageType;
  /** Base64 without a data: prefix, as the API wants it. */
  data: string;
  /** data: URL for the thumbnail. Not a blob: URL, which the CSP's img-src
   * does not allow. */
  previewUrl: string;
}

// Keep image drafts by composer key across navigation in this tab.
const emptyImages: Attachment[] = [];
const draftImages = new Map<string, Attachment[]>();
const imageListeners = new Set<() => void>();

function getDraftImages(key: string) {
  return draftImages.get(key) ?? emptyImages;
}

function updateDraftImages(key: string, images: Attachment[]) {
  if (images.length) draftImages.set(key, images);
  else if (!draftImages.delete(key)) return;
  for (const notify of imageListeners) notify();
}

function subscribeDraftImages(notify: () => void) {
  imageListeners.add(notify);
  return () => {
    imageListeners.delete(notify);
  };
}

export function useDraftImages(key: string) {
  return useSyncExternalStore(subscribeDraftImages, () => getDraftImages(key));
}

export function clearDraftImages(key: string) {
  updateDraftImages(key, emptyImages);
}

/** Moves the images of one draft onto another, after the target's own. */
export function moveDraftImages(from: string, to: string) {
  const moving = getDraftImages(from);
  if (from === to || !moving.length) return;
  updateDraftImages(
    to,
    [...getDraftImages(to), ...moving].slice(0, MAX_IMAGES),
  );
  updateDraftImages(from, emptyImages);
}

/** A non-image file waiting to be uploaded to the agent workspace on send. */
export interface FileAttachment {
  id: string;
  name: string;
  mimeType: string;
  size: number;
  file: File;
  /** Workspace-relative path once uploaded (e.g. .agenthold/attachments/...). */
  uploadedPath?: string;
  /** Set when created from a >= 32 KiB paste so the user can inline it if desired. */
  fromLargePaste?: boolean;
  /** True while a large paste is being written to the draft dir. */
  uploading?: boolean;
  /** Original pasted text for large pastes (allows converting back to inline text). */
  pasteText?: string;
}

/** The API's wire form of an image attachment. */
export function toImagePayload(list: Attachment[]) {
  return list.map(({ mimeType, data }) => ({ mimeType, data }));
}

export function isImageType(t: string): t is ImageType {
  return (IMAGE_TYPES as readonly string[]).includes(t);
}

export function utf8ByteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}

export function createLargePasteFile(text: string): File {
  return new File([text], LARGE_PASTE_NAME, { type: 'text/plain' });
}

/** The draft path of a large paste; unique per attachment id. */
export function draftPath(id: string, name: string): string {
  return `${DRAFT_DIR}/${id.slice(0, 8)}-${sanitizeAttachmentName(name)}`;
}

async function putFile(agentId: string, path: string, file: File) {
  const res = await fetch(contentUrl(agentId, path), {
    method: 'PUT',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/octet-stream' },
    body: file,
  });
  if (!res.ok) {
    let msg = `Could not upload ${file.name} (${res.status})`;
    try {
      const j = (await res.json()) as { error?: string };
      if (j.error) msg = j.error;
    } catch {
      // non-JSON error body
    }
    throw new Error(msg);
  }
}

/** Best-effort removal of a draft file the user discarded. */
function deleteDraft(agentId: string, path: string) {
  void fetch(
    `/api/v1/agents/${encodeURIComponent(agentId)}/files?path=${encodeURIComponent(path)}`,
    { method: 'DELETE', credentials: 'same-origin' },
  ).catch(() => {});
}

function sanitizeAttachmentName(name: string): string {
  const base = name.split(/[/\\]/).pop()?.trim() || 'attachment';
  const cleaned = base.replace(/[^a-zA-Z0-9._-]/g, '_');
  return cleaned || 'attachment';
}

export interface UploadedAttachment {
  id: string;
  name: string;
  path: string;
  size: number;
}

/**
 * Uploads non-image file attachments to `.agenthold/attachments/<name>` inside
 * the agent's workspace so the agent can read them directly.
 */
export async function uploadFileAttachments(
  agentId: string,
  files: FileAttachment[],
): Promise<UploadedAttachment[]> {
  const results: UploadedAttachment[] = [];
  for (const item of files) {
    if (item.uploadedPath) {
      results.push({
        id: item.id,
        name: item.name,
        path: item.uploadedPath,
        size: item.size,
      });
      continue;
    }
    const path = item.fromLargePaste
      ? draftPath(item.id, item.name)
      : `.agenthold/attachments/${item.id.slice(0, 8)}-${sanitizeAttachmentName(item.name)}`;
    await putFile(agentId, path, item.file);
    results.push({ id: item.id, name: item.name, path, size: item.size });
  }
  return results;
}

function readBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onerror = () => reject(r.error ?? new Error('Could not read the file'));
    r.onload = () => {
      const s = String(r.result);
      resolve(s.slice(s.indexOf(',') + 1));
    };
    r.readAsDataURL(file);
  });
}

/**
 * Images and general files attached to the message being written. Images stay
 * inline as base64 (`items`); any other file (PDF, text, JSON, code, logs,
 * large paste) is held in `files` to be uploaded to the agent workspace.
 */
export function useAttachments(draftKey: string, agentId?: string) {
  const items = useDraftImages(draftKey);
  const [files, setFiles] = useState<FileAttachment[]>([]);
  const [error, setError] = useState<string | null>(null);
  // Files uploaded ahead of sending live on the previous agent: upload them
  // again on send when the draft moves to another agent.
  const [filesAgent, setFilesAgent] = useState(agentId);
  if (filesAgent !== agentId) {
    setFilesAgent(agentId);
    if (files.some((f) => f.uploadedPath))
      setFiles(files.map((f) => ({ ...f, uploadedPath: undefined })));
  }

  const add = useCallback(
    async (incoming: File[]) => {
      if (incoming.length === 0) return;
      const problems: string[] = [];
      const imageFiles: File[] = [];
      const otherFiles: File[] = [];

      for (const f of incoming) {
        if (isImageType(f.type)) imageFiles.push(f);
        else otherFiles.push(f);
      }

      const imageRoom = MAX_IMAGES - getDraftImages(draftKey).length;
      const validImages = imageFiles.filter((f) => {
        if (f.size <= MAX_IMAGE_BYTES) return true;
        problems.push(`${f.name || 'Image'} is over 5 MB`);
        return false;
      });
      if (validImages.length > imageRoom)
        problems.push(`At most ${MAX_IMAGES} images`);

      const addedImages: Attachment[] = [];
      for (const f of validImages.slice(0, Math.max(imageRoom, 0))) {
        try {
          const data = await readBase64(f);
          addedImages.push({
            id: crypto.randomUUID(),
            name: f.name || 'pasted image',
            mimeType: f.type as ImageType,
            data,
            previewUrl: `data:${f.type};base64,${data}`,
          });
        } catch {
          problems.push(`Could not read ${f.name || 'the image'}`);
        }
      }

      const fileRoom = MAX_FILES - files.length;
      const validOthers = otherFiles.filter((f) => {
        if (f.size <= MAX_FILE_BYTES) return true;
        problems.push(`${f.name || 'File'} is over 20 MB`);
        return false;
      });
      if (validOthers.length > fileRoom)
        problems.push(`At most ${MAX_FILES} files`);

      const addedFiles: FileAttachment[] = validOthers
        .slice(0, Math.max(fileRoom, 0))
        .map((f) => ({
          id: crypto.randomUUID(),
          name: f.name || 'attachment',
          mimeType: f.type || 'application/octet-stream',
          size: f.size,
          file: f,
        }));

      setError(problems.length ? problems.join('. ') : null);
      if (addedImages.length)
        updateDraftImages(
          draftKey,
          [...getDraftImages(draftKey), ...addedImages].slice(0, MAX_IMAGES),
        );
      if (addedFiles.length)
        setFiles((cur) => [...cur, ...addedFiles].slice(0, MAX_FILES));
    },
    [draftKey, files.length],
  );

  const addLargePaste = useCallback(
    (text: string): FileAttachment | null => {
      const fileRoom = MAX_FILES - files.length;
      if (fileRoom <= 0) {
        setError(`At most ${MAX_FILES} files`);
        return null;
      }
      const f = createLargePasteFile(text);
      const id = crypto.randomUUID();
      const entry: FileAttachment = {
        id,
        name: f.name,
        mimeType: 'text/plain',
        size: f.size,
        file: f,
        fromLargePaste: true,
        pasteText: text,
      };
      setError(null);
      if (agentId) {
        // Write it to the agent right away. If that fails the chip stays and
        // the upload is retried on send.
        entry.uploading = true;
        const path = draftPath(id, f.name);
        putFile(agentId, path, f)
          .then(() =>
            setFiles((cur) =>
              cur.map((x) =>
                x.id === id
                  ? { ...x, uploading: false, uploadedPath: path }
                  : x,
              ),
            ),
          )
          .catch(() =>
            setFiles((cur) =>
              cur.map((x) => (x.id === id ? { ...x, uploading: false } : x)),
            ),
          );
      }
      setFiles((cur) => [...cur, entry].slice(0, MAX_FILES));
      return entry;
    },
    [files.length, agentId],
  );

  function restoreImages(images: Pick<Attachment, 'mimeType' | 'data'>[]) {
    const current = getDraftImages(draftKey);
    if (current.length + images.length > MAX_IMAGES) {
      setError('Remove draft images before editing this queued message.');
      return false;
    }
    const restored = images.map(({ mimeType, data }, i) => ({
      id: crypto.randomUUID(),
      name: `Queued image ${i + 1}`,
      mimeType,
      data,
      previewUrl: `data:${mimeType};base64,${data}`,
    }));
    updateDraftImages(draftKey, [...current, ...restored]);
    setError(null);
    return true;
  }

  const remove = useCallback(
    (id: string) => {
      setError(null);
      updateDraftImages(
        draftKey,
        getDraftImages(draftKey).filter((a) => a.id !== id),
      );
    },
    [draftKey],
  );

  const removeFile = useCallback(
    (id: string) => {
      setError(null);
      const gone = files.find((a) => a.id === id);
      if (agentId && gone?.fromLargePaste && gone.uploadedPath)
        deleteDraft(agentId, gone.uploadedPath);
      setFiles((cur) => cur.filter((a) => a.id !== id));
    },
    [agentId, files],
  );

  const clearFiles = useCallback(() => {
    setFiles([]);
    setError(null);
  }, []);

  const clear = useCallback(() => {
    clearDraftImages(draftKey);
    clearFiles();
  }, [draftKey, clearFiles]);

  return {
    items,
    files,
    error,
    add,
    restoreImages,
    addLargePaste,
    remove,
    removeFile,
    clearFiles,
    clear,
  };
}
