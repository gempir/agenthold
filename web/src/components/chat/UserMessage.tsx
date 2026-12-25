import { useState, type ReactNode } from 'react';
import { ImageOff, RotateCw } from 'lucide-react';
import { Lightbox } from '@/components/chat/Lightbox';
import { eventImageUrl } from '@/lib/fullEvent';
import type { PromptImage } from '@/lib/session';
import { cn } from '@/lib/utils';

/** One attached image; one that is loaded by URL shows its progress and failure. */
function MessageImage({
  src,
  alt,
  remote,
  onView,
}: {
  src: string;
  alt: string;
  remote: boolean;
  onView: () => void;
}) {
  const [status, setStatus] = useState<'loading' | 'done' | 'failed'>(
    remote ? 'loading' : 'done',
  );
  const [attempt, setAttempt] = useState(0);
  if (status === 'failed')
    return (
      <button
        type="button"
        onClick={() => {
          setAttempt((n) => n + 1);
          setStatus('loading');
        }}
        className="flex h-40 w-56 max-w-full flex-col items-center justify-center gap-2 rounded-xl border bg-card/60 text-xs text-muted-foreground hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
      >
        <ImageOff className="size-4" aria-hidden />
        <span role="alert">Couldn’t load the image</span>
        <span className="flex items-center gap-1 font-medium">
          <RotateCw className="size-3" aria-hidden />
          Retry
        </span>
      </button>
    );
  return (
    <button
      type="button"
      aria-label={`View ${alt.toLowerCase()}`}
      aria-busy={status === 'loading'}
      disabled={status === 'loading'}
      onClick={onView}
      className={cn(
        'block rounded-xl focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none',
        status === 'loading'
          ? 'h-40 w-56 max-w-full border bg-card/60 motion-safe:animate-pulse'
          : 'cursor-zoom-in',
      )}
    >
      <img
        key={attempt}
        src={src}
        alt={alt}
        onLoad={() => setStatus('done')}
        onError={() => remote && setStatus('failed')}
        className={cn(
          'max-h-64 max-w-full rounded-xl border object-contain',
          status === 'loading' && 'opacity-0',
        )}
      />
    </button>
  );
}

/** The images sent with a message; a click opens them in the lightbox. */
function MessageImages({
  images,
  sessionId,
}: {
  images: PromptImage[];
  sessionId?: string;
}) {
  const [viewing, setViewing] = useState<number | null>(null);
  const shown = images.map((im, i) => ({
    src:
      im.ref && sessionId
        ? eventImageUrl(sessionId, im.ref)
        : `data:${im.mimeType};base64,${im.data}`,
    alt: images.length > 1 ? `Attached image ${i + 1}` : 'Attached image',
  }));
  return (
    <>
      <div className="flex flex-wrap justify-end gap-2">
        {shown.map((im, i) => (
          <MessageImage
            key={images[i].ref ? im.src : i}
            src={im.src}
            alt={im.alt}
            remote={Boolean(images[i].ref)}
            onView={() => setViewing(i)}
          />
        ))}
      </div>
      <Lightbox
        images={shown}
        index={viewing}
        onIndexChange={setViewing}
        onClose={() => setViewing(null)}
      />
    </>
  );
}

export function UserMessage({
  text,
  images,
  sessionId,
  author,
  children,
}: {
  text: string;
  images?: PromptImage[];
  /** Needed for images that are loaded by reference. */
  sessionId?: string;
  author?: string;
  children?: ReactNode;
}) {
  return (
    <div className="group/user-msg ml-auto flex max-w-[85%] flex-col items-end gap-1">
      {author && (
        <span className="px-1 text-xs text-muted-foreground">{author}</span>
      )}
      {images?.length ? (
        <MessageImages images={images} sessionId={sessionId} />
      ) : null}
      {text && (
        <p className="rounded-2xl rounded-br-md bg-secondary px-3.5 py-2 text-prose wrap-anywhere whitespace-pre-wrap text-secondary-foreground">
          {text}
        </p>
      )}
      {children}
    </div>
  );
}
