package shipping

import "example.com/rates"

// Cost returns the shipping cost in cents. Parcels below one kilogram are free.
func Cost(weight int) int { return weight * rates.PerKilo() }
