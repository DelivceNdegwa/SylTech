"""Django's Redis cache, minus a per-call cost.

Django's RedisCacheClient.get_client() builds a new redis.Redis object on *every* cache operation.
Building one copies ~160 response callbacks, which measured at roughly a third of a cached request's
time here. A redis.Redis client is thread-safe (it only borrows connections from the shared pool), so
we build one per pool and reuse it. Behaviour is otherwise identical. hiredis (C) parses replies.
"""

import threading

from django.core.cache.backends.redis import RedisCache, RedisCacheClient


class ReusingRedisCacheClient(RedisCacheClient):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self._clients: dict[int, object] = {}
        self._lock = threading.Lock()

    def get_client(self, key=None, *, write=False):
        index = self._get_connection_pool_index(write)
        client = self._clients.get(index)
        if client is None:
            with self._lock:
                client = self._clients.get(index)
                if client is None:
                    client = self._client(connection_pool=self._get_connection_pool(write))
                    self._clients[index] = client
        return client


class FastRedisCache(RedisCache):
    def __init__(self, server, params):
        super().__init__(server, params)
        self._class = ReusingRedisCacheClient
