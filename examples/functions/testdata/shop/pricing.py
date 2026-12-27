"""An ordinary application function with a package-relative dependency."""

from .policy import DEFAULT_DISCOUNT


def calculate(price, /, *, discount=DEFAULT_DISCOUNT):
    return price * (1.0 - discount)
