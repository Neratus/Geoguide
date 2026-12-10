@authentication
Feature: Authentication and session lifecycle

  Scenario Outline: Authenticate using either account identifier
    Given a verified technical user without a second factor or password expiry
    When the user authenticates using their <identifier> and correct password
    Then authentication succeeds and an access token and refresh cookie are issued
    And the authenticated profile is accessible
    Examples:
      | identifier       |
      | username         |
      | normalized email |

  Scenario: Incorrect password is rejected
    Given a verified technical user without a second factor or password expiry
    When the user authenticates using an incorrect password
    Then authentication is rejected with code "INVALID_CREDENTIALS"
    And no session is issued

  Scenario: Unknown account is rejected without revealing account existence
    Given a unique unused username and email
    When the visitor attempts to authenticate with the unused email and a candidate password
    Then authentication is rejected with code "INVALID_CREDENTIALS"
    And no session is issued

  Scenario: Refresh rotates credentials and replay revokes the session
    Given an authenticated technical user
    When the user refreshes the session using the current refresh cookie and CSRF header
    Then a different refresh cookie and a usable access token are issued
    When the user repeats the refresh using the previous refresh cookie
    Then refresh is rejected
    And the rotated session can no longer authenticate or refresh

  Scenario: Logout revokes access and refresh
    Given an authenticated technical user
    When the user logs out using the refresh cookie and CSRF header
    Then logout succeeds and clears the refresh cookie
    And the saved access token and refresh cookie are rejected

  Scenario: Refresh requires an allowed origin and CSRF header
    Given an authenticated technical user
    When the user attempts refresh without the CSRF header
    Then refresh is forbidden
    When the user attempts refresh with a disallowed origin
    Then refresh is forbidden
    And the original refresh cookie remains usable with valid CSRF and origin
