"""Check the local gRPC health service using the configured transport."""
import os
from pathlib import Path

import grpc
from grpc_health.v1 import health_pb2 as pb, health_pb2_grpc as rpc

from .auth import _env_bool, requires_client_certificate
from .config import CONFIG


def channel():
    target = f"localhost:{CONFIG.grpc_port}"
    if not _env_bool("GRPC_TLS_ENABLED"):
        return grpc.insecure_channel(target)
    ca = os.getenv("GRPC_TLS_CA")
    cert = key = None
    if requires_client_certificate():
        cert = Path(os.environ["GRPC_TLS_CERT"]).read_bytes()
        key = Path(os.environ["GRPC_TLS_KEY"]).read_bytes()
    creds = grpc.ssl_channel_credentials(Path(ca).read_bytes() if ca else None, key, cert)
    name = os.getenv("GRPC_TLS_SERVER_NAME") or "docreader"
    return grpc.secure_channel(target, creds, options=[("grpc.ssl_target_name_override", name)])


if __name__ == "__main__":
    with channel() as conn:
        reply = rpc.HealthStub(conn).Check(pb.HealthCheckRequest(), timeout=3)
        raise SystemExit(reply.status != pb.HealthCheckResponse.SERVING)
