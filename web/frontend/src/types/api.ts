export interface StatusResponse {
  camera_online: boolean;
  live_streaming: boolean;
  recording: {
    running: boolean;
  };
}
