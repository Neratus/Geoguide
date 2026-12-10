@registration
Feature: Email registration and activation

  Scenario: Activate a new account without submitting a password twice
    Given a unique unused username and email
    When the visitor registers with the username and email only
    Then registration is pending and no session is issued
    And a registration OTP is delivered to the registered email
    When the visitor activates the account using that OTP and a new password
    Then activation succeeds
    And authentication with the new password succeeds

  Scenario: An unactivated account cannot authenticate
    Given a pending technical account with a registration OTP
    When the visitor attempts to authenticate with a candidate password
    Then authentication is rejected without issuing a session

  Scenario: Invalid activation code does not change credentials
    Given a pending technical account with a registration OTP
    When the visitor submits an incorrect registration OTP and a valid new password
    Then the activation is rejected with code "INVALID_VERIFICATION_CODE"
    And the account remains pending
    When the visitor submits the correct registration OTP and a valid new password
    Then activation succeeds

  Scenario: A consumed registration code cannot be reused
    Given a technical account activated using a registration OTP
    When the visitor repeats the activation request with a different password
    Then activation is rejected
    And only the original password authenticates

  Scenario: Recovery of a pending registration
    Given a pending technical account with a registration OTP
    When the visitor completes password recovery using a recovery OTP and a new password
    Then the email is verified and the new password authenticates
    And the original registration OTP cannot activate the account
