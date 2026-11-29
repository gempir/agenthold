import { useState, type ReactNode } from 'react';
import { Lightbox } from '@/components/chat/Lightbox';

type MessageImage = { mimeType: string; data: string };

/** The images sent with a message; a click opens them in the lightbox. */
function MessageImages({ images }: { images: MessageImage[] }) {
  const [viewing, setViewing] = useState<number | null>(null);
  const shown = images.map((im, i) => ({
    src: `data:${im.mimeType};base64,${im.data}`,
    alt: images.length > 1 ? `Attached image ${i + 1}` : 'Attached image',
  }));
  return (
    <>
      <div className="flex flex-wrap justify-end gap-2">
        {shown.map((im, i) => (
          <button
            key={i}
            type="button"
            aria-label={`View ${im.alt.toLowerCase()}`}
            onClick={() => setViewing(i)}
            className="block cursor-zoom-in rounded-xl focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <img
              src={im.src}
              alt={im.alt}
              className="max-h-64 max-w-full rounded-xl border object-contain"
            />
          </button>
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
  author,
  children,
}: {
  text: string;
  images?: MessageImage[];
  author?: string;
  children?: ReactNode;
}) {
  return (
    <div className="group/user-msg ml-auto flex max-w-[85%] flex-col items-end gap-1">
      {author && (
        <span className="px-1 text-xs text-muted-foreground">{author}</span>
      )}
      {images?.length ? <MessageImages images={images} /> : null}
      {text && (
        <p className="rounded-xl rounded-br-sm border border-border bg-secondary px-3.5 py-2 text-prose wrap-anywhere whitespace-pre-wrap text-secondary-foreground">
          {text}
        </p>
      )}
      {children}
    </div>
  );
}
