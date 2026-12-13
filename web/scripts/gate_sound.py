#!/usr/bin/env python3
"""Generates the sound of the castle gate on the login page (needs numpy).

    python3 scripts/gate_sound.py [output.wav]

By default it overwrites modules/client/public/sound/gate.wav. The timings follow
the "Castle gate" animations of style.css: the grille rises from 0 to 0.8s, the
doors swing from 0.4s and stop at 1.5s. The random seed is fixed: the same script
always gives the same sound.

What to change: the weights of `dry` (the mix) and `ECHO`, then the pitches of the
moans, in Hz.
"""

import sys
import wave
from pathlib import Path

import numpy as np

RATE = 32000
DURATION = 3.4
DOORS_STOP = 1.5
ECHO = 0.16
OUTPUT = Path(__file__).resolve().parent.parent / "modules/client/public/sound/gate.wav"

N = int(RATE * DURATION)
t = np.arange(N) / RATE
rng = np.random.default_rng(66)


def unit(x):
    return x / np.max(np.abs(x))


def envelope(points):
    """Straight lines between (time, value) points."""
    return np.interp(t, [p[0] for p in points], [p[1] for p in points])


def wander(per_second, low, high):
    """A random value that drifts between low and high."""
    knots = rng.uniform(low, high, int(DURATION * per_second) + 2)
    return np.interp(t * per_second, np.arange(len(knots)), knots)


def convolve(x, h):
    n = 1 << int(np.ceil(np.log2(len(x) + len(h))))
    return np.fft.irfft(np.fft.rfft(x, n) * np.fft.rfft(h, n), n)[:N]


def lowpass(x, cutoff, order=2):
    f = np.fft.rfftfreq(len(x), 1 / RATE)
    return np.fft.irfft(np.fft.rfft(x) / np.sqrt(1 + (f / cutoff) ** (2 * order)), len(x))


def ring(modes, length):
    """What a piece of metal sounds like when hit: (frequency, decay, level) tones."""
    at = np.arange(int(RATE * length)) / RATE
    return sum(a * np.exp(-at / decay) * np.sin(2 * np.pi * f * at) for f, decay, a in modes)


def hit(at, modes, width):
    start, n = int(at * RATE), int(width * RATE)
    x = np.zeros(N)
    x[start : start + n] = rng.normal(0, 1, n) * np.hanning(n)
    return unit(convolve(x, ring(modes, 3)))


def moan(pitch, level, chatter, tilt):
    """A hinge that sticks and slips. Slightly stretched partials sound like metal."""
    f = envelope(pitch) * wander(6, 0.96, 1.04) * wander(30, 0.985, 1.015)
    phase = 2 * np.pi * np.cumsum(f) / RATE
    s = sum(np.sin(k * (1 + 0.0025 * k) * phase + rng.uniform(0, 6)) * k**-tilt for k in range(1, 22))
    slip = 2 * np.pi * np.cumsum(wander(5, *chatter)) / RATE
    s *= 0.55 + 0.45 * np.clip(np.sin(slip) * 1.6, -1, 1) * wander(5, 0.4, 1)
    return unit(s) * envelope(level)


# Hinges: a low moan, another one a tritone above, and what is left of a squeak.
low = moan(
    [(0.2, 62), (0.6, 88), (1.05, 132), (1.4, 104), (2.0, 55), (5.5, 50)],
    [(0.15, 0), (0.45, 0.6), (1.0, 1), (1.35, 0.9), (1.6, 0.4), (2.1, 0)],
    chatter=(9, 17),
    tilt=0.75,
)
tritone = moan(
    [(0.2, 90), (0.6, 124), (1.05, 187), (1.4, 139), (2.0, 78), (5.5, 70)],
    [(0.4, 0), (0.7, 0.5), (1.1, 0.8), (1.45, 0.5), (1.9, 0)],
    chatter=(13, 23),
    tilt=0.85,
)
squeak = moan(
    [(0.5, 210), (0.9, 330), (1.15, 415), (1.5, 250), (5.5, 200)],
    [(0.6, 0), (0.95, 0.5), (1.2, 0.6), (1.5, 0)],
    chatter=(18, 31),
    tilt=0.9,
)
iron = ring(
    [
        (96, 0.16, 1),
        (167, 0.14, 1),
        (271, 0.12, 0.9),
        (438, 0.09, 0.7),
        (655, 0.1, 0.8),
        (1010, 0.09, 0.7),
        (1530, 0.08, 0.6),
        (2270, 0.06, 0.45),
        (3140, 0.04, 0.3),
    ],
    1.0,
)
groan = low + 0.7 * tritone + 1.0 * squeak
groan = unit(0.5 * unit(groan) + 0.8 * unit(convolve(groan, iron)))
grind = lowpass(groan - lowpass(groan, 380), 4200)
groan = unit(unit(lowpass(groan, 1500)) + 1.5 * unit(grind))

# The ground shakes.
rumble = unit(lowpass(rng.normal(0, 1, N), 85, 3)) * envelope(
    [(0, 0), (0.4, 0.5), (1.2, 1), (1.6, 0.8), (2.1, 0.2), (2.8, 0)]
)

# Grille: heavy chain links. Many short tones each, as a few long ones would beep.
chain = np.zeros(N)
for at in [0.03, 0.15, 0.24, 0.36, 0.45, 0.57, 0.66, 0.76]:
    link = ring(
        [
            (f * rng.uniform(0.93, 1.07), rng.uniform(0.012, 0.028), (180 / f) ** 0.5)
            for f in np.geomspace(180, 1500, 26)
        ],
        0.25,
    )
    link = unit(link * (1 - np.exp(-np.arange(len(link)) / (0.0008 * RATE))))
    start = int(at * RATE)
    chain[start : start + len(link)] += link * rng.uniform(0.5, 1)
chain = unit(chain)

latch = hit(0.01, [(74, 0.18, 1), (133, 0.14, 0.8), (290, 0.025, 0.5), (620, 0.015, 0.25)], 0.004)

# The doors stop: a falling sub, and iron on iron.
after = np.maximum(t - DOORS_STOP, 0)
boom = np.sin(2 * np.pi * (38 * after + 9 * (1 - np.exp(-after * 9)))) * np.exp(-after / 0.35) * (t >= DOORS_STOP)
clang = hit(
    DOORS_STOP,
    [
        (58, 0.4, 1),
        (82, 0.45, 0.9),
        (116, 0.42, 0.8),
        (163, 0.4, 0.8),
        (231, 0.38, 0.7),
        (347, 0.34, 0.65),
        (523, 0.3, 0.6),
        (811, 0.26, 0.5),
        (1240, 0.2, 0.4),
        (1890, 0.14, 0.3),
        (2750, 0.09, 0.2),
    ],
    0.003,
)

dry = 1.25 * groan + 0.3 * rumble + 0.6 * chain + 0.5 * latch + 0.55 * boom + 0.75 * clang

tail = np.arange(int(RATE * 3.5)) / RATE
room = lowpass(rng.normal(0, 1, len(tail)) * np.exp(-tail / 0.28), 1600)
room /= np.sqrt(np.sum(room**2))

out = np.tanh(1.9 * unit(dry + ECHO * convolve(dry, room)))
out = unit(out) * 0.95 * envelope([(0, 1), (2.6, 1), (DURATION, 0)])

path = Path(sys.argv[1]) if len(sys.argv) > 1 else OUTPUT
with wave.open(str(path), "wb") as f:
    f.setnchannels(1)
    f.setsampwidth(2)
    f.setframerate(RATE)
    f.writeframes((out * 32767).astype("<i2").tobytes())
print(f"{path}: {DURATION}s")
