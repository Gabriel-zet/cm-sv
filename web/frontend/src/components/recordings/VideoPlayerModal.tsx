import { useEffect, useRef, useState } from "react";
import { X } from "lucide-react";
import { streamUrl } from "@/lib/api";

type VideoPlayerModalProps = {
  filename: string;
  onClose: () => void;
};

const MODAL_CLOSE_FALLBACK_MS = 150;

export function VideoPlayerModal({ filename, onClose }: VideoPlayerModalProps) {
  const dialogRef = useRef<HTMLDivElement>(null);
  const closeButtonRef = useRef<HTMLButtonElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const closingTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [open, setOpen] = useState(false);
  const [closing, setClosing] = useState(false);

  useEffect(() => {
    if (videoRef.current) videoRef.current.src = streamUrl(filename);
    const frame = requestAnimationFrame(() => setOpen(true));
    closeButtonRef.current?.focus();
    return () => {
      cancelAnimationFrame(frame);
      if (closingTimer.current !== null) clearTimeout(closingTimer.current);
      if (videoRef.current) {
        videoRef.current.pause();
        videoRef.current.removeAttribute("src");
        videoRef.current.load();
      }
    };
  }, []);

  function close() {
    if (closing) return;
    setClosing(true);
    setOpen(false);
    videoRef.current?.pause();
    const closeDuration = Number.parseFloat(
      getComputedStyle(document.documentElement).getPropertyValue("--modal-close-dur"),
    );
    closingTimer.current = setTimeout(
      onClose,
      Number.isFinite(closeDuration) && closeDuration > 0 ? closeDuration : MODAL_CLOSE_FALLBACK_MS,
    );
  }

  useEffect(() => {
    function handleKeyDown(event: KeyboardEvent) {
      if (event.key === "Escape") close();
    }
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  });

  return (
    <div
      className="video-modal-backdrop"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) close();
      }}
    >
      <div
        aria-labelledby="video-modal-title"
        aria-modal="true"
        className={`t-modal${open ? " is-open" : ""}${closing ? " is-closing" : ""}`}
        ref={dialogRef}
        role="dialog"
      >
        <header className="video-modal-header">
          <h2 id="video-modal-title">{filename}</h2>
          <button
            aria-label="Fechar reprodutor"
            className="icon-button"
            onClick={close}
            ref={closeButtonRef}
            type="button"
          >
            <X aria-hidden="true" size={18} />
          </button>
        </header>
        <video
          aria-label="Reprodutor de gravação"
          autoPlay
          className="video-modal-player"
          controls
          ref={videoRef}
          src={streamUrl(filename)}
        />
      </div>
    </div>
  );
}
