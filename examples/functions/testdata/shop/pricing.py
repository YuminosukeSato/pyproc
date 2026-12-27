"""An ordinary application function with a package-relative dependency."""

from .policy import DEFAULT_DISCOUNT, Discount


def calculate(price: float, /, *, discount: float = DEFAULT_DISCOUNT) -> float:
    """Apply the application's default discount when the caller omits it."""
    return Discount(discount).apply(price)
