"""Discount policy for the example application."""

from dataclasses import dataclass
from typing import Final

DEFAULT_DISCOUNT: Final = 0.1


@dataclass(frozen=True)
class Discount:
    """Apply the same discount rate to any price."""

    __rate: Final[float]

    def apply(self, price: float) -> float:
        """Return the discounted price."""
        return price * (1.0 - self.__rate)
