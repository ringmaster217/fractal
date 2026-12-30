/** Stands in for the events socket: specs say what the server publishes. */
export class FakeSocket {
  readyState: number = WebSocket.OPEN;
  onopen?: () => void;
  onmessage?: (message: { data: string }) => void;
  onclose?: () => void;
  private sequence = 0;

  send(): void {
    // Subscriptions need no answer here.
  }

  close(): void {
    this.readyState = WebSocket.CLOSED;
  }

  emit(topic: string, type: string, resourceType: string, resourceId: string, payload: unknown) {
    const sequence = String(++this.sequence);
    this.onmessage?.({
      data: JSON.stringify({ sequence, topic, type, resourceType, resourceId, payload }),
    });
  }
}
