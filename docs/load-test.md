# Load test

`make load` builds the server and runs `e2e/load/load.ts` against it. It makes 20,000 one-second films, scans them, times the requests that browsing makes, transcodes one two-minute film and streams it: 100 viewers at playing speed, then 20 fetching as fast as they can, with others browsing throughout.

It leaves out what would need more setting up, so read the numbers with that in mind:

- No TMDB key, so the films have no overviews, cast or artwork: the database and the search index are smaller than a real library's.
- Server and load generator are on one machine and talk over loopback: no network, no slow disk. The media was in the page cache.
- One film is streamed, from the built-in storage location.

## Results

Measured on 2026-12-30, on Linux.

### 20,000 films, 100 streams

Machine: 16 × AMD Ryzen 7 7840U w/ Radeon  780M Graphics, 61 GiB of memory. Server and load generator share it.

- First scan: 232 s (86 files a second).
- Scan again with nothing changed: 0.5 s.
- Memory after scanning: 152 MiB resident.

| Request, one at a time | median | 95th |
| --- | --- | --- |
| First page of films | 22 ms | 28 ms |
| A later page | 21 ms | 27 ms |
| Recently added | 18 ms | 21 ms |
| Unwatched, counted | 16 ms | 19 ms |
| One film | 1.0 ms | 1.3 ms |
| Search | 5.5 ms | 10 ms |
| Search, misspelt | 5.1 ms | 8.9 ms |
| Suggestions | 7.3 ms | 11 ms |
| Continue watching | 0.6 ms | 1.2 ms |

#### 100 streams at playing speed

- 2000 segment requests in 60 s, 0 failed.
- Sent 16.2 MiB a second.
- Segment: median 1.8 ms, 95th 3.7 ms, 99th 4.7 ms.
- Browsing meanwhile (527 requests): median 11 ms, 95th 26 ms, 99th 27 ms.
- Server: 0.28 CPU cores on average, 298 MiB resident at most.

#### 20 streams as fast as they can

- 23476 segment requests in 15 s, 0 failed.
- Sent 758.1 MiB a second.
- Segment: median 10.0 ms, 95th 19 ms, 99th 25 ms.
- Browsing meanwhile (115 requests): median 27 ms, 95th 47 ms, 99th 54 ms.
- Server: 2.18 CPU cores on average, 160 MiB resident at most.

## Reading them

Nothing failed. A list page of 20,000 films is answered in about 20 ms and a search in under 15 ms. 100 streams at playing speed cost the server under a third of one processor core; flat out it sent over 700 MiB a second, well past what a home network carries. Resident memory stayed under 300 MiB. The first scan is the slow part: a few minutes, spent running ffprobe on each file.
