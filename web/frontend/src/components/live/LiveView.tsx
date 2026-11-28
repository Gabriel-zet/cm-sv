import { useEffect, useRef, useState } from "react";
import { getLiveHlsUrl, getLiveMjpegUrl } from "@/lib/api";

type LiveViewProps = {
  active: boolean;
};

type LiveMode = "mjpeg" | "hls";
type StreamError = "connection" | "hls-unsupported" | null;

export function LiveView({ active }: LiveViewProps) {
  const imageRef = useRef<HTMLImageElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const [mode, setMode] = useState<LiveMode>("mjpeg");
  const [streamError, setStreamError] = useState<StreamError>(null);

  const releaseMedia = () => {
    imageRef.current?.removeAttribute("src");
    const video = videoRef.current;
    if (video) {
      video.pause();
      video.removeAttribute("src");
      video.load();
    }
  };

  useEffect(() => {
    const image = imageRef.current;
    const video = videoRef.current;

    setStreamError(null);
    image?.removeAttribute("src");
    if (video) {
      video.pause();
      video.removeAttribute("src");
      video.load();
    }

    if (!active) return;

    if (mode === "mjpeg" && image) {
      image.src = getLiveMjpegUrl();
    } else if (mode === "hls" && video) {
      if (!video.canPlayType("application/vnd.apple.mpegurl")) {
        setStreamError("hls-unsupported");
        return;
      }
      video.src = getLiveHlsUrl();
      video.load();
    }

    return () => {
      image?.removeAttribute("src");
      if (video) {
        video.pause();
        video.removeAttribute("src");
        video.load();
      }
    };
  }, [active, mode]);

  return (
    <div className="live-view">
      <div className="live-controls" role="tablist" aria-label="Modo da transmissão">
        <button
          aria-selected={mode === "mjpeg"}
          className="live-mode-button"
          onClick={() => setMode("mjpeg")}
          role="tab"
          type="button"
        >
          MJPEG
        </button>
        <button
          aria-selected={mode === "hls"}
          className="live-mode-button"
          onClick={() => setMode("hls")}
          role="tab"
          type="button"
        >
          HLS
        </button>
      </div>
      <div className="live-viewport" data-testid="live-viewport">
        <img
          alt="Transmissão ao vivo"
          className="live-image"
          data-testid="live-player"
          hidden={!active || mode !== "mjpeg" || streamError !== null}
          onError={() => {
            if (active && mode === "mjpeg") {
              releaseMedia();
              setStreamError("connection");
            }
          }}
          ref={imageRef}
        />
        <video
          autoPlay
          className="live-video"
          controls
          data-testid="live-video"
          hidden={!active || mode !== "hls" || streamError !== null}
          muted
          onError={() => {
            if (active && mode === "hls") {
              releaseMedia();
              setStreamError("connection");
            }
          }}
          playsInline
          ref={videoRef}
        />
        {(!active || streamError) && (
          <p aria-live="polite" className="live-inactive-message" role={streamError ? "status" : undefined}>
            {streamError === "hls-unsupported"
              ? "HLS não é suportado neste navegador. Selecione MJPEG."
              : streamError === "connection"
                ? "Não foi possível conectar à transmissão ao vivo."
              : "A transmissão será iniciada ao abrir esta visualização."}
          </p>
        )}
      </div>
      <p className="live-caption">
        Transmissão {mode === "mjpeg" ? "MJPEG" : "HLS"} · quadro vertical 8:9
      </p>
    </div>
  );
}
