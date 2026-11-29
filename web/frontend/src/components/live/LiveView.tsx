import type Hls from "hls.js";
import { useEffect, useRef, useState } from "react";
import { LensSelector, type LensView } from "@/components/shared/LensSelector";
import { getLiveHlsUrl, getLiveMjpegUrl } from "@/lib/api";

type LiveViewProps = {
  active: boolean;
};

type LiveMode = "mjpeg" | "hls";
type StreamError = "connection" | "hls-unsupported" | null;

const LENS_CAPTION: Record<LensView, string> = {
  full: "quadro vertical 8:9",
  top: "câmera superior 16:9",
  bottom: "câmera inferior 16:9",
};

export function LiveView({ active }: LiveViewProps) {
  const imageRef = useRef<HTMLImageElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const hlsRef = useRef<Hls | null>(null);
  const [mode, setMode] = useState<LiveMode>("mjpeg");
  const [lens, setLens] = useState<LensView>("full");
  const [streamError, setStreamError] = useState<StreamError>(null);
  const [pageVisible, setPageVisible] = useState(
    () => typeof document === "undefined" || document.visibilityState !== "hidden",
  );
  const streamActive = active && pageVisible;

  useEffect(() => {
    const syncVisibility = () => {
      setPageVisible(document.visibilityState !== "hidden");
    };
    const handlePageHide = () => setPageVisible(false);
    const handlePageShow = () => setPageVisible(document.visibilityState !== "hidden");

    document.addEventListener("visibilitychange", syncVisibility);
    window.addEventListener("pagehide", handlePageHide);
    window.addEventListener("pageshow", handlePageShow);
    return () => {
      document.removeEventListener("visibilitychange", syncVisibility);
      window.removeEventListener("pagehide", handlePageHide);
      window.removeEventListener("pageshow", handlePageShow);
    };
  }, []);

  const releaseMedia = () => {
    if (hlsRef.current) {
      hlsRef.current.destroy();
      hlsRef.current = null;
    }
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
    let cancelled = false;

    setStreamError(null);
    if (hlsRef.current) {
      hlsRef.current.destroy();
      hlsRef.current = null;
    }
    image?.removeAttribute("src");
    if (video) {
      video.pause();
      video.removeAttribute("src");
      video.load();
    }

    if (!streamActive) return;

    if (mode === "mjpeg" && image) {
      image.src = getLiveMjpegUrl();
    } else if (mode === "hls" && video) {
      void import("hls.js")
        .then(({ default: HlsLib }) => {
          if (cancelled) return;
          if (HlsLib.isSupported()) {
            const hls = new HlsLib({
              lowLatencyMode: false,
              liveSyncDurationCount: 2,
              manifestLoadingMaxRetry: 4,
              manifestLoadingRetryDelay: 500,
              xhrSetup(xhr) {
                xhr.withCredentials = true;
              },
            });
            hlsRef.current = hls;

            let recoveredMediaError = false;
            hls.on(HlsLib.Events.MANIFEST_PARSED, () => {
              void video.play().catch(() => undefined);
            });
            hls.on(HlsLib.Events.ERROR, (_event, data) => {
              if (!data.fatal) return;
              if (data.type === HlsLib.ErrorTypes.MEDIA_ERROR && !recoveredMediaError) {
                recoveredMediaError = true;
                hls.recoverMediaError();
                return;
              }
              releaseMedia();
              setStreamError("connection");
            });

            hls.loadSource(getLiveHlsUrl());
            hls.attachMedia(video);
          } else if (video.canPlayType("application/vnd.apple.mpegurl")) {
            video.src = getLiveHlsUrl();
            video.load();
          } else {
            setStreamError("hls-unsupported");
          }
        })
        .catch(() => {
          if (!cancelled) {
            setStreamError("connection");
          }
        });
    }

    return () => {
      cancelled = true;
      if (hlsRef.current) {
        hlsRef.current.destroy();
        hlsRef.current = null;
      }
      image?.removeAttribute("src");
      if (video) {
        video.pause();
        video.removeAttribute("src");
        video.load();
      }
    };
  }, [streamActive, mode]);

  return (
    <div className="live-view">
      <div className="live-toolbar">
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
        <LensSelector onChange={setLens} value={lens} />
      </div>
      <div
        className={`live-viewport live-viewport--lens-${lens}`}
        data-lens={lens}
        data-testid="live-viewport"
      >
        <img
          alt="Transmissão ao vivo"
          className={`live-image lens-media--${lens}`}
          data-testid="live-player"
          hidden={!streamActive || mode !== "mjpeg" || streamError !== null}
          onError={() => {
            if (streamActive && mode === "mjpeg") {
              releaseMedia();
              setStreamError("connection");
            }
          }}
          ref={imageRef}
        />
        <video
          autoPlay
          className={`live-video lens-media--${lens}`}
          controls
          data-testid="live-video"
          hidden={!streamActive || mode !== "hls" || streamError !== null}
          muted
          onError={() => {
            if (streamActive && mode === "hls") {
              releaseMedia();
              setStreamError("connection");
            }
          }}
          playsInline
          ref={videoRef}
        />
        {(!streamActive || streamError) && (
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
        Transmissão {mode === "mjpeg" ? "MJPEG" : "HLS"} · {LENS_CAPTION[lens]}
      </p>
    </div>
  );
}
