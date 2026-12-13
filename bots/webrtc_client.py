"""Synchronous message exchange over a reliable, ordered WebRTC data channel."""

import asyncio
import json
import math
import threading
from urllib.request import Request, urlopen

from aiortc import RTCConfiguration, RTCPeerConnection, RTCSessionDescription


def post_offer(offer_url, description, timeout, **fields):
    body = json.dumps({"type": description.type, "sdp": description.sdp, **fields}).encode()
    request = Request(offer_url, data=body, headers={"Content-Type": "application/json"})
    with urlopen(request, timeout=timeout) as response:
        return json.load(response)


class WebRTCClient:
    """Open a data channel and exchange text or binary messages with a peer."""

    def __init__(
        self, offer_url, *, channel_label, ice_servers=(), signal=post_offer,
        connect_timeout=20.0, timeout=5.0,
    ):
        timeouts = (connect_timeout,) if timeout is None else (connect_timeout, timeout)
        if not all(math.isfinite(t) and t > 0 for t in timeouts):
            raise ValueError("WebRTC timeouts must be finite and positive")
        self._timeout = timeout
        self._connect_timeout = connect_timeout
        self._pending = None
        self._peer = None
        self._channel = None
        self._closed = False

        self._loop = asyncio.new_event_loop()
        self._thread = threading.Thread(target=self._run_loop, name="webrtc-client", daemon=True)
        self._thread.start()
        try:
            self._wait(
                self._connect(offer_url, channel_label, list(ice_servers), signal, connect_timeout),
                connect_timeout,
            )
        except BaseException:
            self.close()
            raise

    def _run_loop(self):
        try:
            self._loop.run_forever()
        finally:
            tasks = asyncio.all_tasks(self._loop)
            for task in tasks:
                task.cancel()
            if tasks:
                self._loop.run_until_complete(asyncio.gather(*tasks, return_exceptions=True))
            self._loop.close()

    def _wait(self, coroutine, timeout):
        future = asyncio.run_coroutine_threadsafe(coroutine, self._loop)
        try:
            return future.result(timeout=timeout)
        except TimeoutError:
            future.cancel()
            raise TimeoutError("Timed out waiting for the WebRTC peer") from None
        except BaseException:
            future.cancel()
            raise

    async def _connect(self, offer_url, channel_label, ice_servers, signal, timeout):
        self._peer = RTCPeerConnection(RTCConfiguration(iceServers=ice_servers))
        self._channel = self._peer.createDataChannel(channel_label, ordered=True)
        ready = asyncio.Event()

        @self._channel.on("open")
        def on_open():
            ready.set()

        @self._channel.on("close")
        def on_close():
            ready.set()
            self._connection_lost()

        @self._peer.on("connectionstatechange")
        def on_state():
            if self._peer.connectionState in ("failed", "closed"):
                ready.set()
                self._connection_lost()

        self._channel.on("message", self._receive)
        await self._peer.setLocalDescription(await self._peer.createOffer())
        answer = await asyncio.to_thread(signal, offer_url, self._peer.localDescription, timeout)
        if answer.get("type") != "answer":
            raise ConnectionError("Signaling endpoint did not return an SDP answer")
        await self._peer.setRemoteDescription(RTCSessionDescription(sdp=answer["sdp"], type="answer"))
        await ready.wait()
        if self._channel.readyState != "open":
            raise ConnectionError("WebRTC connection closed during setup")

    def _connection_lost(self):
        if self._pending is not None:
            future, _ = self._pending
            if not future.done():
                future.set_exception(ConnectionError("WebRTC peer disconnected"))

    def _receive(self, message):
        if self._pending is None:
            return
        future, matches_reply = self._pending
        if future.done():
            return
        try:
            matched = matches_reply is None or matches_reply(message)
        except Exception as error:
            future.set_exception(error)
            return
        if matched:
            future.set_result(message)

    async def _exchange(self, message, matches_reply):
        if self._channel.readyState != "open":
            raise ConnectionError("WebRTC data channel is closed")
        if self._pending is not None:
            raise RuntimeError("A WebRTC peer request is already pending")
        future = self._loop.create_future()
        self._pending = future, matches_reply
        try:
            self._channel.send(message)
            return await future
        finally:
            self._pending = None

    def exchange(self, message, *, matches_reply=None):
        """Send a message and wait for the first reply accepted by matches_reply."""
        if self._closed:
            raise RuntimeError("WebRTC client is closed")
        return self._wait(self._exchange(message, matches_reply), self._timeout)

    async def _close_peer(self):
        if self._peer is not None:
            await self._peer.close()

    def close(self):
        if self._closed:
            return
        self._closed = True
        try:
            self._wait(self._close_peer(), self._connect_timeout)
        finally:
            self._loop.call_soon_threadsafe(self._loop.stop)
            self._thread.join()
